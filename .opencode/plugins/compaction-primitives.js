// .opencode/plugins/compaction-primitives.js
// Compaction hook: injects a compact operational-primitives rule block
// into every compaction context so critical routing/primitive rules survive compaction.

export const id = "compaction-primitives";

export const server = async ({ client, directory }) => {
    return {
        "experimental.session.compacting": async (input, output) => {
            output.context.push(
                `## Operational Primitives (injected by compaction-primitives plugin)

### Runtime & Project Primitives
- Run commands through the \`vh-agent-harness\` exec family — \`exec-ro\` for read-only inspection, \`exec\` for mutation or runtime — never host-level python/node/pytest/npm directly (see \`docs/ai/shell-execution.md\`).
- The runtime shape is project-specific: read \`.vh-agent-harness/run-shape.yml\` instead of assuming a container. A \`host-shell\` project runs commands on the host; a \`docker-compose\` project names containers \`<compose-project>-<service>-<index>\` (first replica \`-1\`) unless it declares \`container_name\`.
- Project specifics (API base, routes, the NAMES of credential variables and how they are loaded) live in the project overlay and, when one exists, \`docs/ai/codebase-operational-primitives.md\`; never edit this managed file to add them, and never carry secret VALUES into it.

### Git Mutation Routing
- Only the \`committer\` agent (C) may execute git mutations, through the gated-commit protocol — and only where \`core/gated-commit\` is selected in \`.vh-agent-harness/vh-harness-profile.yml\`.
- All other agents MUST delegate to \`committer\` for any git write where that route is wired. On profiles without the capability the committer agent is NOT wired: preserve the work, report the missing route, and request separately-authorized activation (\`capabilities: [core/gated-commit]\`) or operator handling — never probe the route or fall back to raw git. See \`.opencode/docs/git-execution-routing.md\`.
- Operator escape hatch: \`SKIP_COMMIT_GATE=1\` is honored only by \`commit-gate.sh\` run from a host terminal; inside OpenCode it is refused, and it has no effect on the shell-guard plugin, which suppresses no rule.

### Shell Guard
- The shell-guard plugin mechanically refuses six generic high-risk patterns (ad-hoc apt installs, user/group mutation, ssh host-key bypass, scp deploys, system \`/tmp\` access, raw git mutation). The Docker-socket, secret-on-CLI and similar project classes are NOT core rules — they are denied only where a project adds them to its own \`forbidden-patterns.project.js\`; treat them as forbidden regardless.
- Do NOT paraphrase commands to evade the guard — read the rule's \`why\` and use the canonical alternative.

### Temporary File Hygiene
- Use \`./tmp/\` for transient artifacts — never system \`/tmp/\`.
- Never commit \`./tmp/\` contents or ad hoc scratch files.
- Clean up temporary scripts/logs/downloads when the task completes.

Reference: docs/ai/codebase-operational-primitives.md (when one exists; do not fail when absent)`,
            );
        },
    };
};

export default {
    id,
    server,
};
