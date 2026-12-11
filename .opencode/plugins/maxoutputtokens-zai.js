/**
 * MaxOutputTokens plugin — model-keyed output-token cap (overlay pack unit).
 *
 * Ships with the `zai-max-output-tokens` overlay pack and renders to
 * `.opencode/plugins/maxoutputtokens-zai.js`. It hooks into `chat.params` to
 * ASSIGN a maxOutputTokens value on LLM requests for the models its rule table
 * matches. Every other request is left exactly as OpenCode core prepared it.
 *
 * Why the plugin assigns (and may RAISE the value)
 * ────────────────────────────────────────────────
 * OpenCode core seeds the top-level `maxOutputTokens` BEFORE plugins run:
 *
 *     min(model.limit.output, 32_000)
 *
 * `OUTPUT_TOKEN_MAX = 32_000` is a core constant (provider transform); the
 * runtime flag OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX replaces that 32_000.
 * A model that declares a larger output limit is therefore still capped at
 * 32k.
 *
 * For a matched model with a declared output limit the plugin assigns:
 *
 *     target = rule.maxOutputTokens                             (131072)
 *              lowered by model.limit.output                   when a positive number
 *              lowered by OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX
 *                                                              when a positive integer
 *
 * Both factors can only LOWER the rule default. The flag therefore never
 * raises the target above the rule default. Core passes the assigned value
 * straight through to the provider request (`max_tokens`).
 *
 * Three cases leave the request completely untouched — no field is read,
 * injected, or changed:
 *
 *   1. an UNMATCHED model (see the rule table below);
 *   2. a matched model with NO declared output limit, or one that is not a
 *      positive number (the missing-limit guard: the incoming value stays as
 *      core seeded it, even when the runtime flag is set);
 *   3. an opted-out project (see "Opt-out").
 *
 * Trade-off: a larger cap is a weaker output-size bound. It weakens defense
 * layer #2 below (a runaway or looping generation can run longer before it
 * hits the cap); defense layer #1 (stream timeouts) is unaffected.
 *
 * Opt-out
 * ────────────────────────────────────────────────
 * The policy is ON for a project by default. A project opts out by writing
 *
 *     .opencode/repo-configs/maxoutputtokens-zai.json      {"enabled": false}
 *
 * The file is read on EVERY chat.params call, relative to the project the
 * plugin is rendered into (never cached — an edit applies to the next call,
 * no restart):
 *
 *   - absent file                              → ON
 *   - JSON object with "enabled": true         → ON
 *   - JSON object with "enabled": false        → OFF
 *   - malformed JSON, a non-object, or an
 *     "enabled" that is not a boolean          → OFF, with one logged warning
 *     per state on stderr (a broken file never silently keeps the cap on)
 *
 * The opt-out is a FILE, not an edit to this plugin or a deselection of the
 * pack: a pack unit is overwritten from the embedded copy on every
 * `vh-agent-harness update`, and a deselected pack leaves its rendered files
 * in place (they keep loading). The harness never renders, seeds or rewrites
 * the opt-out file — it is entirely the project's.
 *
 * Design: pattern-keyed allowlist
 * ────────────────────────────────────────────────
 * An earlier blanket version applied maxOutputTokens to every model and wrote
 * to `output.options.maxOutputTokens`. Both were wrong:
 *
 *   1. The chat.params output schema declares `maxOutputTokens` as a
 *      top-level field, NOT inside `output.options`. Writing into
 *      `output.options` caused it to leak as an extra/unknown parameter
 *      into provider-specific request bodies.
 *
 *   2. Bedrock Anthropic rejects unknown parameters with HTTP 400
 *      "Extra inputs are not permitted". A blanket rule broke the
 *      commit-reviewer leaves entirely.
 *
 * Only models whose key (providerID/id) matches a rule receive the assignment.
 * Bedrock / Anthropic models are therefore excluded.
 *
 * Defense layers:
 *   1. provider.options.timeout + chunkTimeout  (opencode.json)  — kills stuck streams
 *   2. maxOutputTokens via this plugin          (chat.params)     — caps output size
 */

import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

export const id = "maxoutputtokens-zai";

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);

// OpenCode core's runtime flag for its own output-token seed. Read only —
// this plugin never sets it.
const OUTPUT_TOKEN_MAX_ENV = "OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX";

// OPT_OUT_REL_PATH — the project's opt-out file, repo-relative. Never
// rendered by the pack (see the header).
export const OPT_OUT_REL_PATH = ".opencode/repo-configs/maxoutputtokens-zai.json";

/**
 * Rule table: first match wins, unmatched models are skipped.
 *
 * Each entry: { pattern: RegExp, maxOutputTokens: number }
 *   - pattern is tested against "<providerID>/<modelID>" (substring match,
 *     case-insensitive)
 *   - maxOutputTokens is the rule's default target; the model's declared
 *     limit and the env knob can only lower it (see the header)
 *   - Bedrock / Anthropic models are intentionally excluded because they
 *     reject maxOutputTokens ("Extra inputs are not permitted").
 */
const MAX_OUTPUT_TOKEN_RULES = Object.freeze([
    Object.freeze({ pattern: /zai-coding-plan/i, maxOutputTokens: 131072 }),
    Object.freeze({ pattern: /glm/i, maxOutputTokens: 131072 }),
]);

/**
 * Find the first matching rule for a model key, or null if none match.
 * Exported for testability.
 */
export function findRule(modelKey) {
    for (const rule of MAX_OUTPUT_TOKEN_RULES) {
        if (rule.pattern.test(modelKey)) return rule;
    }
    return null;
}

/**
 * Mirrors core's runtime-flag rule: a positive integer, or undefined.
 */
function positiveInteger(raw) {
    const value = Number(raw);
    if (Number.isInteger(value) && value > 0) return value;
    return undefined;
}

/**
 * Lowers `current` to `candidate` when candidate is a positive number
 * smaller than current; otherwise returns current unchanged.
 */
function lower(current, candidate) {
    if (typeof candidate === "number" && candidate > 0 && candidate < current) return candidate;
    return current;
}

/**
 * The output-token target for a model: the rule default, lowered by each
 * factor that is present and valid (see the header). Returns null when the
 * caller must leave the request untouched: a model that matches no rule, or a
 * matched model whose declared output limit is missing or not a positive
 * number.
 * `env` is injectable for tests; it defaults to process.env.
 * Exported for testability.
 */
export function resolveMaxOutputTokens(model, env) {
    const e = env || process.env;
    // Build the match key from providerID and model id.
    // SDK Model type uses `id` (not `modelID`).
    const modelKey = `${model?.providerID ?? ""}/${model?.id ?? ""}`;

    const rule = findRule(modelKey);
    if (!rule) return null; // unmatched → skip entirely

    // Missing-limit guard: without a positive declared output limit there is
    // nothing to raise the request to, so the incoming value stays untouched.
    const declared = model?.limit?.output;
    if (typeof declared !== "number" || !Number.isFinite(declared) || declared <= 0) return null;

    return lower(lower(rule.maxOutputTokens, declared), positiveInteger(e[OUTPUT_TOKEN_MAX_ENV]));
}

// ---------------------------------------------------------------------------
// Opt-out file (the only file I/O in this module)
// ---------------------------------------------------------------------------

// _warnState: path -> last reported state, so a PERSISTENT invalid file warns
// exactly once and a TRANSITION back to invalid warns again (the dedup
// contract the session-progress config loader uses).
const _warnState = new Map();

function warnInvalid(filePath, detail) {
    if (_warnState.get(filePath) === "invalid") return;
    _warnState.set(filePath, "invalid");
    console.error(
        `[maxoutputtokens-zai] opt-out file invalid at ${filePath}` +
            (detail ? ` (${detail})` : "") +
            `; the output-token cap is OFF for this project until the file is fixed or removed`,
    );
}

/**
 * Reads the project's opt-out decision. NEVER throws: returns
 *   { state: "absent"  | "on" | "off" | "invalid", enabled: boolean }
 * where `enabled` is the policy decision (invalid counts as OFF) and an
 * invalid read is logged once per state. Exported for testability.
 */
export function readOptOut(repoRoot) {
    const filePath = path.join(repoRoot || ".", OPT_OUT_REL_PATH);

    let raw;
    try {
        raw = fs.readFileSync(filePath, "utf8");
    } catch (e) {
        if (e && e.code === "ENOENT") {
            _warnState.set(filePath, "absent");
            return { state: "absent", enabled: true };
        }
        warnInvalid(filePath, (e && e.message) || String(e));
        return { state: "invalid", enabled: false, detail: (e && e.message) || String(e) };
    }

    let parsed;
    try {
        parsed = JSON.parse(raw);
    } catch (e) {
        const detail = (e && e.message) || String(e);
        warnInvalid(filePath, detail);
        return { state: "invalid", enabled: false, detail };
    }
    if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) {
        const detail = "not a JSON object";
        warnInvalid(filePath, detail);
        return { state: "invalid", enabled: false, detail };
    }
    if (typeof parsed.enabled !== "boolean") {
        const detail = `"enabled" must be a boolean, got ${describeValue(parsed.enabled)}`;
        warnInvalid(filePath, detail);
        return { state: "invalid", enabled: false, detail };
    }

    const state = parsed.enabled ? "on" : "off";
    _warnState.set(filePath, state);
    return { state, enabled: parsed.enabled };
}

// describeValue — a short, content-free rendering of a wrong-typed value for
// the warning line.
function describeValue(value) {
    if (value === null) return "null";
    if (Array.isArray(value)) return "an array";
    return `${typeof value} ${JSON.stringify(value)}`;
}

/** Test seam: drops the warn-once state. */
export function __resetWarnStateForTest() {
    _warnState.clear();
}

// ---------------------------------------------------------------------------
// Hook
// ---------------------------------------------------------------------------

// pluginRepoRoot — the rendered plugin lives at
// <repoRoot>/.opencode/plugins/, so up-two is the project root. Never
// process.cwd() (unreliable in the plugin server context).
function pluginRepoRoot() {
    return path.resolve(__dirname, "..", "..");
}

/**
 * Builds the chat.params hook. `options` exists for tests only:
 *   - env      overrides process.env
 *   - repoRoot overrides the plugin-location project root
 * Exported for testability.
 */
export function createChatParamsHook(options) {
    const o = options || {};
    const env = o.env ?? process.env;
    const repoRoot = o.repoRoot ?? pluginRepoRoot();
    return async (input, output) => {
        if (!output || typeof output !== "object") return;

        // Opt-out: read per call (never cached).
        if (!readOptOut(repoRoot).enabled) return;

        const target = resolveMaxOutputTokens(input?.model, env);
        if (target === null) return; // untouched: unmatched, or no declared limit

        // Set the top-level field per the chat.params output schema (see
        // @opencode-ai/plugin/dist/index.d.ts line 209). Writing to
        // output.options.maxOutputTokens would leak the param as an
        // extra/unknown field into provider-specific request bodies.
        output.maxOutputTokens = target;
    };
}

export const server = async () => {
    return {
        "chat.params": createChatParamsHook(),
    };
};

export default { id, server };
