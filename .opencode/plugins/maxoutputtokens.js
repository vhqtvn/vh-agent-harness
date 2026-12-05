/**
 * MaxOutputTokens Plugin — pattern-keyed output-token cap.
 *
 * Hooks into chat.params to ASSIGN a maxOutputTokens value on LLM requests
 * that opt in via the rule table below.  Models not matching any rule are
 * SKIPPED entirely — no field is read, injected, or changed.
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
 * 32k.  This plugin used to be ceiling-only (`current > cap → cap`), so
 * handed 32_000 it did nothing.
 *
 * For a matched model it now assigns:
 *
 *     target = rule.maxOutputTokens                             (131072)
 *              lowered by model.limit.output                   when a positive number
 *              lowered by OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX
 *                                                              when a positive integer
 *
 * Each factor applies only when present; neither present → the rule default.
 * Both factors can only LOWER the target: an explicit operator knob (the env
 * var) wins over the plugin default when it is smaller, and never raises the
 * target above it.
 * Core passes the assigned value straight through to the provider request
 * (`maxTokens`).
 *
 * Trade-off: a larger cap is a weaker output-size bound.  It weakens defense
 * layer #2 below (a runaway or looping generation can run longer before it
 * hits the cap); defense layer #1 (stream timeouts) is unaffected.
 *
 * Design: pattern-keyed opt-in allowlist
 * ───────────────────────────────────────
 * Previous versions applied maxOutputTokens to every model unconditionally
 * and wrote to `output.options.maxOutputTokens`.  Both were wrong:
 *
 *   1. The chat.params output schema declares `maxOutputTokens` as a
 *      top-level field, NOT inside `output.options`.  Writing into
 *      `output.options` caused it to leak as an extra/unknown parameter
 *      into provider-specific request bodies.
 *
 *   2. Bedrock Anthropic (claude-opus-4-7) rejects unknown parameters
 *      with HTTP 400 "Extra inputs are not permitted".  A blanket rule
 *      broke commit-reviewer Leaf A entirely.
 *
 * The new design uses an explicit allowlist.  Only models whose key
 * (providerID/id) matches a rule receive injection.  Bedrock / Anthropic
 * Claude is intentionally excluded — it uses `max_tokens`, not
 * `maxOutputTokens`, and will reject the parameter.
 *
 * Defense layers:
 *   1. provider.options.timeout + chunkTimeout  (opencode.jsonc)  — kills stuck streams
 *   2. maxOutputTokens via this plugin          (chat.params)     — caps output size
 */

export const id = "maxoutputtokens";

// Set to false to disable the plugin without deleting the file.
const ENABLED = true;

// OpenCode core's runtime flag for its own output-token seed.  Read only —
// this plugin never sets it.
const OUTPUT_TOKEN_MAX_ENV = "OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX";

/**
 * Rule table: first match wins, unmatched models are skipped.
 *
 * Each entry: { pattern: RegExp, maxOutputTokens: number }
 *   - pattern is tested against "<providerID>/<modelID>"
 *   - maxOutputTokens is the rule's default target; the model's declared
 *     limit and the env knob can only lower it (see the header)
 *   - Bedrock / Anthropic Claude is explicitly excluded because it
 *     rejects maxOutputTokens ("Extra inputs are not permitted").
 */
const MAX_OUTPUT_TOKEN_RULES = [
    { pattern: /zai-coding-plan/i, maxOutputTokens: 131072 },
    { pattern: /glm/i, maxOutputTokens: 131072 },
];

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
 * factor that is present (see the header).  Returns null for a model that
 * matches no rule — the caller must then leave the request untouched.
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

    const limit = model?.limit;
    return lower(lower(rule.maxOutputTokens, limit?.output), positiveInteger(e[OUTPUT_TOKEN_MAX_ENV]));
}

/**
 * Builds the chat.params hook.  `options` exists for tests only:
 *   - enabled  overrides the module-level ENABLED switch
 *   - env      overrides process.env
 * Exported for testability.
 */
export function createChatParamsHook(options) {
    const o = options || {};
    const enabled = o.enabled ?? ENABLED;
    const env = o.env ?? process.env;
    return async (input, output) => {
        if (!output) return;
        if (!enabled) return;

        const target = resolveMaxOutputTokens(input.model, env);
        if (target === null) return; // unmatched → skip injection entirely

        // Set the top-level field per the chat.params output schema (see
        // @opencode-ai/plugin/dist/index.d.ts line 209).  The previous
        // version wrote to output.options.maxOutputTokens, which may have
        // caused the param to leak as an extra/unknown field into
        // provider-specific request bodies (triggering Bedrock's
        // "Extra inputs are not permitted").
        output.maxOutputTokens = target;
    };
}

export const server = async () => {
    return {
        "chat.params": createChatParamsHook(),
    };
};

export default { id, server };
