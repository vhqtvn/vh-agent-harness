/**
 * MaxOutputTokens Plugin — compatibility shim (inert).
 *
 * This file no longer carries any policy. The model-specific output-token cap
 * that used to live here moved out of the domain-free core into an overlay
 * pack. Core carries no provider or model name, so this header does not name
 * the pack, its plugin or its opt-out file either. To find the pack that
 * carries the output-token cap: `vh-agent-harness overlay list` prints every
 * shipped pack (selected or available), and `vh-agent-harness guide` explains
 * the overlay system; that pack's README documents the matching rule, the
 * assigned value and the per-project opt-out.
 *
 * Why this file still exists
 * ────────────────────────────────────────────────
 * Every install already has `.opencode/plugins/maxoutputtokens.js`, and a
 * plain render overwrites platform_managed files. Leaving a file here is what
 * retires the former behaviour in EXISTING installs: the managed overwrite on
 * `vh-agent-harness update` replaces the policy plugin with this inert shell.
 * Removing the path from the corpus instead would leave every installed copy
 * untouched and still enforcing the old rule table.
 *
 * What the shim guarantees
 * ────────────────────────────────────────────────
 *   - the loader shape every install already relies on: `{ id, server }`,
 *     registering exactly the `chat.params` hook;
 *   - the hook NEVER mutates `output` — no field is read, injected, or
 *     changed, for any model, whatever the runtime flags are;
 *   - no model rule, no provider or model name, no vendor-branded identifier
 *     of the pack, no file I/O, no module loading.
 *
 * A copy that was hand-edited, or one whose provenance the harness cannot
 * prove, is preserved by the origin-hash divergence check rather than
 * overwritten, and keeps running whatever it contains. Compare the installed
 * file with this source to tell which one a project has.
 */

export const id = "maxoutputtokens";

/**
 * The `chat.params` hook. Deliberately empty: it returns nothing and touches
 * nothing, so OpenCode keeps the request exactly as core prepared it.
 */
async function chatParams() {
    // Inert by design (see the header).
}

export const server = async () => {
    return {
        "chat.params": chatParams,
    };
};

export default { id, server };
