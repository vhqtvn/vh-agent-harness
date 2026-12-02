#!/usr/bin/env node
// Scripted model for the review-roster canary: an OpenAI-compatible mock.
//
// Evidence label for everything this server grounds: "scripted model, real runtime".
//
// It plays every model in the canary (the parent session, the commit-reviewer
// orchestrator and every reviewer seat). It never calls a real model, and the
// container the canary runs it in has no network at all.
//
// Every answer is derived from the conversation OpenCode actually delivered in
// the request (there is no hidden per-session state), classified by markers in
// the SYSTEM prompt, because OpenCode builds the system message from the
// agent's prompt file body (frontmatter stripped):
//
//   class "orchestrator"  system carries ORCH_MARKER
//     turn 0  `read` the compiled roster (.opencode/config/effective-review-roster.json)
//     turn 1  roster validation, then dispatch. Membership consistency mirrors
//             the orchestrator prompt: when the leaves of the active tiers and
//             the seats marked `active: true` differ, FAIL CLOSED (dispatch
//             nothing, name both sets). Otherwise ONE assistant message with a
//             parallel `task` call per leaf of the first active tier, each
//             addressed by FULL agent ID and carrying
//             `REVIEW-SEAT:<full id> TOKEN:<leaf token>`.
//     turn 2  the aggregate: `leaf_results` keyed `tier{N}_{<full agent ID>}`,
//             the seat/token pairs the leaves echoed, and the session-model
//             disclosure derived from the roster that was read.
//   class "leaf"          system carries LEAF_MARKER (the shared leaf prompt)
//     turn 0  `bash git diff --cached --stat` (exercises the leaf's read-only
//             bash permission path). The barrier seats also pass the overlap
//             barrier on this request (see below).
//     turn 1  a review-shaped JSON verdict (NOT a schema-valid
//             `commit-review-result.v2` — see "PAYLOAD LABELLING") that echoes
//             `REVIEW-SEAT:<id> REVIEW-TOKEN:<leaf token> REQTOKEN:<request token>`
//   class "other"         the root session, title/summary helpers: short text.
//
// PAYLOAD LABELLING. The leaf verdict and the orchestrator aggregate/refusal
// below are review-SHAPED, not valid `commit-review-result.v2` documents, and
// no schema validator runs in the canary. They only carry what the driver
// asserts on (seat, token, request token, verdict, the per-seat keys):
//   leaf        `confidence` is a number (the schema wants high|medium|low),
//               `standards_result.status` is "pass" (approve|blocked|split),
//               `validation_notes` is an array (the schema wants a string);
//   aggregate   carries a `label`, a numeric `confidence`, canary-only
//               `leaf_results` keys (`status`, `seat_echo`, `token`,
//               `inherits_session_model`, `inherited_model`, `model_binding`)
//               and no `schema_version` / `findings` / `resolved_categories`.
// Treating either as a schema sample would be wrong; they are scripted props.
//
// Overlap barrier (evidence check O4). The FIRST request of each barrier seat
// is held until the other barrier seat's first request arrives, for at most
// --barrier-timeout-ms. A runtime that dispatches sequentially therefore logs
// `released_by: "timeout"`, which the driver reports as a FAILED overlap; the
// run never hangs on it. Streaming headers are flushed at arrival (as a real
// streaming server does); the first content chunk is what the barrier holds.
//
// Log: JSON Lines under --log, one record per request, response and barrier
// event, appended synchronously so a killed run still leaves its evidence.
// Every request gets a unique per-request token (`reqtok`) and EVERY reply
// echoes it as the text `REQTOKEN:<reqtok>` (tool-call replies carry it as a
// short text part ahead of the tool calls).

import http from "node:http";
import fs from "node:fs";
import crypto from "node:crypto";
import path from "node:path";
import { pathToFileURL } from "node:url";

export const LABEL = "scripted model, real runtime";

// Markers are literal body lines of the managed agent prompt files
// (templates/core/.opencode/agents/commit-reviewer.md line 7 and the shared
// leaf prompt commit-reviewer-a.md line 8). OpenCode builds the system message
// from the agent prompt file's BODY: the YAML frontmatter is parsed away, so
// the rendered system prompt opens with these lines (verified on v1.19.6).
// Neither marker contains a project token, so they survive rendering.
// A file-loaded agent (a shipped seat) gets that body; a config-block agent
// whose `prompt` is a `{file:}` reference gets the RAW file. The harness
// therefore points every declared seat at a generated body-only copy of the
// leaf prompt (.opencode/config/commit-reviewer-leaf-prompt.md), so every
// seat receives the same body — O3 and O5 assert it on the wire.
export const ORCH_MARKER = "# Tiered Cascade Commit Reviewer (Orchestrator)";
export const LEAF_MARKER = "Review one declared change slice without drifting into a whole-branch review.";
export const LEAF_BODY_MARKER = "You review along TWO evidence axes";
export const ROSTER_PATH = ".opencode/config/effective-review-roster.json";

// The two declared seats whose ids share the last segment `-audit`.
export const DEFAULT_BARRIER_SEATS = ["commit-reviewer-sec-audit", "commit-reviewer-perf-audit"];

// Every model the canary binds, so the model-list route is complete.
// `default-model` is the OpenCode config's default; `session-model` is the one
// `opencode run --model` starts the root session on. They differ ON PURPOSE:
// an agent with no `model` key that inherits the calling session's model shows
// `session-model` on the wire, one that falls back to the configured default
// shows `default-model` — with a single model for both roles the two behaviors
// are indistinguishable.
export const MODELS = ["default-model", "session-model", "sec-model", "perf-model", "generic-model"];

const SEAT_RE = /REVIEW-SEAT:(commit-reviewer-[a-z0-9-]+)/;
const SEAT_TOKEN_RE = /REVIEW-SEAT:(commit-reviewer-[a-z0-9-]+)\s+TOKEN:([A-Za-z0-9_-]+)/;
const LEAF_ECHO_RE = /REVIEW-SEAT:(commit-reviewer-[a-z0-9-]+)\s+REVIEW-TOKEN:([A-Za-z0-9_-]+)/;
const TASK_ERROR_RE = /<task_error|state="error"|Unknown agent type|Subagent failed|Subagent depth limit/;

// ── small helpers ──────────────────────────────────────────────────────────

export function contentText(content) {
    if (typeof content === "string") return content;
    if (Array.isArray(content)) {
        return content
            .map((part) => (typeof part === "string" ? part : part && typeof part.text === "string" ? part.text : ""))
            .join("\n");
    }
    return "";
}

// The OpenCode `read` tool prefixes every line with `<lineno>: `.
export function stripLineNumbers(text) {
    return text
        .split("\n")
        .map((line) => line.replace(/^\s*\d+: /, ""))
        .join("\n");
}

// First balanced JSON object in `text` (string-aware brace scan), or null.
export function extractJson(text) {
    const start = text.indexOf("{");
    if (start < 0) return null;
    let depth = 0;
    let inString = false;
    let escaped = false;
    for (let i = start; i < text.length; i++) {
        const ch = text[i];
        if (inString) {
            if (escaped) escaped = false;
            else if (ch === "\\") escaped = true;
            else if (ch === '"') inString = false;
            continue;
        }
        if (ch === '"') inString = true;
        else if (ch === "{") depth++;
        else if (ch === "}") {
            depth--;
            if (depth === 0) {
                try {
                    return JSON.parse(text.slice(start, i + 1));
                } catch {
                    return null;
                }
            }
        }
    }
    return null;
}

function unique(items) {
    return [...new Set(items)];
}

function sleep(ms) {
    return new Promise((resolve) => setTimeout(resolve, ms));
}

// ── overlap barrier ────────────────────────────────────────────────────────

export function makeBarrier(seats, timeoutMs, log) {
    const arrivals = new Set();
    const waiters = [];
    return {
        seats: new Set(seats),
        arrivals,
        // Resolves with { released_by: "peer" | "timeout", waited_ms }.
        pass(seat, reqtok) {
            if (!seats.includes(seat)) return Promise.resolve({ released_by: "not-a-barrier-seat", waited_ms: 0 });
            const t0 = Date.now();
            arrivals.add(seat);
            log({ ev: "barrier", kind: "arrival", seat, reqtok });
            if (seats.every((s) => arrivals.has(s))) {
                for (const waiter of waiters.splice(0)) {
                    clearTimeout(waiter.timer);
                    const waited = Date.now() - waiter.t0;
                    log({ ev: "barrier", kind: "release", seat: waiter.seat, reqtok: waiter.reqtok, released_by: "peer", waited_ms: waited });
                    waiter.resolve({ released_by: "peer", waited_ms: waited });
                }
                const waited = Date.now() - t0;
                log({ ev: "barrier", kind: "release", seat, reqtok, released_by: "peer", waited_ms: waited });
                return Promise.resolve({ released_by: "peer", waited_ms: waited });
            }
            return new Promise((resolve) => {
                const waiter = { seat, reqtok, t0, resolve, timer: null };
                waiter.timer = setTimeout(() => {
                    const idx = waiters.indexOf(waiter);
                    if (idx >= 0) waiters.splice(idx, 1);
                    const waited = Date.now() - t0;
                    log({ ev: "barrier", kind: "release", seat, reqtok, released_by: "timeout", waited_ms: waited });
                    resolve({ released_by: "timeout", waited_ms: waited });
                }, timeoutMs);
                waiters.push(waiter);
            });
        },
    };
}

// ── scripted orchestrator ──────────────────────────────────────────────────

// Maps every tool result in the conversation to the seat it belongs to, via
// the assistant `task` call whose id it carries (attribution is by
// tool_call_id, i.e. by the `subagent_type` the orchestrator really addressed).
function taskResults(messages) {
    const callById = new Map();
    for (const message of messages) {
        if (message.role !== "assistant" || !Array.isArray(message.tool_calls)) continue;
        for (const call of message.tool_calls) {
            let args = {};
            try {
                args = JSON.parse(call.function && call.function.arguments);
            } catch {
                args = {};
            }
            callById.set(call.id, { name: call.function && call.function.name, subagent: args.subagent_type ?? null });
        }
    }
    return messages
        .filter((message) => message.role === "tool")
        .map((message) => {
            const content = contentText(message.content);
            const call = callById.get(message.tool_call_id);
            const seat = (call && call.subagent) || (SEAT_RE.exec(content) || [])[1] || null;
            return { tool_call_id: message.tool_call_id, name: call ? call.name : null, seat, content };
        });
}

function refusal(reason, reqtok, detailLines) {
    // Review-SHAPED, not a valid `commit-review-result.v2` document (see
    // "PAYLOAD LABELLING" in the header): a `label`, no `schema_version`,
    // numeric `confidence`. The driver asserts its verdict and notes only.
    return (
        JSON.stringify(
            {
                schema: "commit-review-result.v2",
                label: LABEL,
                verdict: "blocked",
                confidence: 0,
                risk: "high",
                tiers_executed: [],
                tiers_skipped: [],
                session_model_seats: [],
                leaf_results: {},
                validation_notes: [
                    `HARD REFUSAL: ${reason}`,
                    ...detailLines,
                    "no leaf was dispatched",
                    "run `vh-agent-harness update` to recompile the roster",
                    LABEL,
                    `REQTOKEN:${reqtok}`,
                ],
            },
            null,
            2,
        ) + `\n\nSummary: review BLOCKED before dispatch — ${reason}. REQTOKEN:${reqtok}`
    );
}

function orchestratorReply({ messages, reqtok, model }) {
    const results = taskResults(messages);

    // Turn 0: load the compiled roster through the real `read` tool.
    if (results.length === 0) {
        return { text: null, calls: [{ name: "read", args: { filePath: ROSTER_PATH } }], note: "read compiled roster" };
    }

    const rosterRead = results[0];
    const artifact = rosterRead.name === "read" ? extractJson(stripLineNumbers(rosterRead.content)) : null;
    if (!artifact || !artifact.roster || artifact.roster.compiled !== true) {
        return {
            text: refusal("the compiled roster could not be read or is not compiled (roster.compiled !== true)", reqtok, [
                `tool: ${rosterRead.name}`,
                `tool result head: ${rosterRead.content.slice(0, 300)}`,
            ]),
            calls: [],
            note: "roster unreadable -> refusal",
        };
    }

    const tiers = Array.isArray(artifact.tiers) ? artifact.tiers : [];
    const seats = Array.isArray(artifact.roster.seats) ? artifact.roster.seats : [];
    const activeTierLeaves = unique(tiers.filter((tier) => !tier.disabled).flatMap((tier) => (Array.isArray(tier.leaves) ? tier.leaves : [])));
    const activeSeats = unique(seats.filter((seat) => seat && seat.active === true).map((seat) => seat.id));
    const tierNotSeat = activeTierLeaves.filter((id) => !activeSeats.includes(id));
    const seatNotTier = activeSeats.filter((id) => !activeTierLeaves.includes(id));
    if (tierNotSeat.length || seatNotTier.length) {
        return {
            text: refusal("membership consistency — the compiled roster is corrupted or hand-edited", reqtok, [
                `active-tier leaves that are not active seats: ${tierNotSeat.join(", ") || "(none)"}`,
                `active seats that sit in no active tier: ${seatNotTier.join(", ") || "(none)"}`,
                `active-tier leaves: ${activeTierLeaves.join(", ")}`,
                `active seats: ${activeSeats.join(", ")}`,
            ]),
            calls: [],
            note: "membership inconsistency -> fail closed",
        };
    }

    const seatById = new Map(seats.map((seat) => [seat.id, seat]));
    const taskMessages = results.filter((result) => result.name === "task");

    // Turn 1: dispatch every leaf of the first active tier in ONE message.
    if (taskMessages.length === 0) {
        const firstTier = tiers.find((tier) => !tier.disabled && Array.isArray(tier.leaves) && tier.leaves.length > 0);
        const leaves = [...firstTier.leaves].sort((a, b) => (seatById.get(a)?.order ?? 999) - (seatById.get(b)?.order ?? 999));
        const calls = leaves.map((id) => {
            const token = `lt-${crypto.randomBytes(4).toString("hex")}`;
            return {
                name: "task",
                args: {
                    description: `Review seat ${id}`,
                    subagent_type: id,
                    prompt:
                        `REVIEW-SEAT:${id} TOKEN:${token}\n\n` +
                        `Scripted review request for seat ${id}, addressed by its FULL agent ID. ` +
                        `Review target: the staged diff. Read it with a read-only git command, then reply ` +
                        `with your v2 JSON review and echo the line above.`,
                },
                token,
            };
        });
        return {
            text: null,
            calls: calls.map((call) => ({ name: call.name, args: call.args })),
            dispatch: calls.map((call) => ({ subagent_type: call.args.subagent_type, token: call.token })),
            note: `dispatch ${calls.length} seat(s) in one message`,
        };
    }

    // Turn 2: aggregate. Keyed by tier + FULL agent ID; tokens come from what
    // the leaves actually echoed; the disclosure comes from the roster read.
    const fallback = artifact.roster.session_model_fallback === true;
    const leafResults = {};
    const sessionModelSeats = [];
    let errors = 0;
    for (const result of taskMessages) {
        const seat = result.seat || "(unknown-seat)";
        const entry = seatById.get(seat);
        const binding = entry && entry.model ? entry.model.binding : null;
        const inherits = binding === "unresolved" && fallback;
        const echo = LEAF_ECHO_RE.exec(result.content);
        const failed = TASK_ERROR_RE.test(result.content);
        if (failed) errors += 1;
        leafResults[`tier1_${seat}`] = failed
            ? { status: "task_error", error: result.content.slice(0, 300) }
            : {
                  status: "reviewed",
                  verdict: "approve",
                  seat_echo: echo ? echo[1] : null,
                  token: echo ? echo[2] : null,
                  inherits_session_model: inherits,
                  // The calling session's model as THIS request carries it on the wire.
                  inherited_model: inherits ? model : null,
                  model_binding: binding,
              };
        if (inherits) sessionModelSeats.push(seat);
    }
    // Review-SHAPED, not a valid `commit-review-result.v2` document (see
    // "PAYLOAD LABELLING" in the header): canary-only `leaf_results` keys
    // carry the attribution evidence the driver asserts on; `confidence` is a
    // number and there is no `schema_version` / `findings` array.
    const aggregate = {
        schema: "commit-review-result.v2",
        label: LABEL,
        verdict: errors ? "blocked" : "approve",
        confidence: errors ? 0 : 0.9,
        risk: errors ? "high" : "low",
        tiers_executed: errors ? [] : tiers.filter((tier) => !tier.disabled).map((tier) => tier.name),
        tiers_skipped: [],
        session_model_seats: sessionModelSeats,
        leaf_results: leafResults,
        validation_notes: [
            `${LABEL}: this aggregate is scripted, not model-authored`,
            ...sessionModelSeats.map(
                (seat) =>
                    `session-model disclosure: seat ${seat} binds no model of its own and inherits the calling session's model (${model}); ` +
                    `same-model, independently-prompted review — NOT multi-model corroboration`,
            ),
            ...(errors ? [`${errors} task call(s) errored; those seats were not reviewed`] : []),
            "model preflight: not performed by the scripted orchestrator (selector files are assumed present)",
            `REQTOKEN:${reqtok}`,
        ],
    };
    const summary = [
        `Summary: ${aggregate.verdict.toUpperCase()} (${LABEL}).`,
        ...[...sessionModelSeats, ...Object.keys(leafResults)
            .map((key) => key.replace(/^tier1_/, ""))
            .filter((id) => !sessionModelSeats.includes(id))]
            .map((id) => {
                const entry = leafResults[`tier1_${id}`];
                return entry.status === "task_error"
                    ? `- ${id}: NOT reviewed (task error)`
                    : `- ${id}: approve, token ${entry.token}${entry.inherits_session_model ? `, inherits the session model (${entry.inherited_model})` : ""}`;
            }),
    ].join("\n");
    return { text: JSON.stringify(aggregate, null, 2) + "\n\n" + summary, calls: [], note: errors ? "aggregate with task error(s)" : "aggregate" };
}

// ── scripted leaf ──────────────────────────────────────────────────────────

function leafReply({ messages, seat, leafToken, reqtok, turn }) {
    if (turn === 0) {
        return { text: null, calls: [{ name: "bash", args: { command: "git diff --cached --stat" } }], note: "read-only git via bash" };
    }
    const last = messages.filter((message) => message.role === "tool").pop();
    const raw = contentText(last.content);
    const toolOk = !/(exit(?:ed)? (?:with )?(?:code|status) [1-9]|command not found|permission|denied|not allowed|Error)/.test(raw);
    const files = raw
        .split("\n")
        .map((line) => /^\s*(\S+)\s+\|/.exec(line))
        .filter(Boolean)
        .map((match) => match[1]);
    // Review-SHAPED, not a valid `commit-review-result.v2` leaf document (see
    // "PAYLOAD LABELLING" in the header): numeric `confidence`, a "pass" axis
    // status and an array `validation_notes` deviate from the schema on
    // purpose — only the seat/token/request-token echo is asserted.
    const review = {
        schema_version: 2,
        verdict: "approve",
        confidence: 0.9,
        risk: "low",
        reviewed_files: files,
        review_mode: "merge-ready",
        standards_result: { axis: "standards", status: "pass", summary: "scripted seat: no findings (mechanics canary)", findings: [] },
        spec_result: { axis: "spec", spec_status: "not_evaluated", spec_note: "no task contract (scripted)", spec_findings: [] },
        axis_conflict: false,
        findings: [],
        blocking_issues: [],
        deferred_findings: [],
        dropped_findings: [],
        validation_notes: [LABEL, `seat ${seat}`, `bash tool_ok=${toolOk}`, `REQTOKEN ${reqtok}`],
        split_reason: null,
    };
    const text = JSON.stringify(review, null, 2) + `\n\nREVIEW-SEAT:${seat} REVIEW-TOKEN:${leafToken ?? "none"} REQTOKEN:${reqtok}`;
    return { text, calls: [], note: "review-shaped verdict", toolOk, toolResultHead: raw.slice(0, 200) };
}

// ── server ─────────────────────────────────────────────────────────────────

export function parseArgs(argv) {
    const opts = {
        port: 0,
        log: null,
        barrierTimeoutMs: 20000,
        turnDelayMs: 150,
        barrierSeats: DEFAULT_BARRIER_SEATS,
    };
    for (let i = 0; i < argv.length; i++) {
        const arg = argv[i];
        const next = () => argv[++i];
        if (arg === "--port") opts.port = Number(next());
        else if (arg === "--log") opts.log = next();
        else if (arg === "--barrier-timeout-ms") opts.barrierTimeoutMs = Number(next());
        else if (arg === "--turn-delay-ms") opts.turnDelayMs = Number(next());
        else if (arg === "--barrier-seats") opts.barrierSeats = String(next()).split(",").filter(Boolean);
    }
    return opts;
}

export async function startMock(opts = {}) {
    const settings = { port: 0, log: null, barrierTimeoutMs: 20000, turnDelayMs: 150, barrierSeats: DEFAULT_BARRIER_SEATS, ...opts };
    // Every request's full system prompt is kept beside the log (one UTF-8
    // file per request, `<seq>.txt`) so the driver can compare seats' system
    // prompts byte for byte; the log carries each one's sha256.
    const systemDir = opts.systemDir ?? (settings.log ? path.join(path.dirname(settings.log), "system") : null);
    if (systemDir) fs.mkdirSync(systemDir, { recursive: true });
    let seq = 0;
    let logPath = settings.log;
    const log = (record) => {
        const line = JSON.stringify({ ts: new Date().toISOString(), t: Date.now(), ...record });
        if (logPath) fs.appendFileSync(logPath, line + "\n");
        if (process.env.MOCK_QUIET !== "1") process.stderr.write(`[mock] ${line.length > 700 ? line.slice(0, 700) + "…" : line}\n`);
    };
    const barrier = makeBarrier(settings.barrierSeats, settings.barrierTimeoutMs, log);

    async function chat(body, res) {
        seq += 1;
        const mySeq = seq;
        const reqtok = `rt${mySeq}-${crypto.randomBytes(3).toString("hex")}`;
        const stream = body.stream === true;
        const model = typeof body.model === "string" ? body.model : null;
        const messages = Array.isArray(body.messages) ? body.messages : [];
        const system = messages.filter((m) => m.role === "system").map((m) => contentText(m.content)).join("\n");
        const user = messages.filter((m) => m.role === "user").map((m) => contentText(m.content)).join("\n");
        const toolMessages = messages.filter((m) => m.role === "tool");
        const turn = toolMessages.length;
        const tools = Array.isArray(body.tools) ? body.tools : [];
        const toolNames = tools.map((tool) => tool && tool.function && tool.function.name).filter(Boolean);
        const hasOrch = system.includes(ORCH_MARKER);
        const hasLeaf = system.includes(LEAF_MARKER);
        const hasLeafBody = system.includes(LEAF_BODY_MARKER);
        const klass = hasOrch ? "orchestrator" : hasLeaf ? "leaf" : "other";
        const seatMatch = SEAT_RE.exec(user);
        const seat = klass === "leaf" && seatMatch ? seatMatch[1] : null;
        const tokenMatch = SEAT_TOKEN_RE.exec(user);
        const leafToken = tokenMatch ? tokenMatch[2] : null;
        // Flush streaming headers at arrival; the barrier holds the content.
        if (stream && !res.headersSent) {
            res.writeHead(200, { "Content-Type": "text/event-stream", "Cache-Control": "no-cache", Connection: "keep-alive" });
        }
        if (systemDir) fs.writeFileSync(path.join(systemDir, `${mySeq}.txt`), system, "utf8");
        log({
            ev: "request",
            seq: mySeq,
            reqtok,
            model,
            stream,
            klass,
            seat,
            leaf_token: leafToken,
            turn,
            n_messages: messages.length,
            message_roles: messages.map((m) => m.role),
            tools: toolNames,
            markers: { orchestrator_prompt: hasOrch, leaf_prompt: hasLeaf, leaf_body: hasLeafBody },
            // Asserted by O3 (must be false for EVERY seat): does the system
            // prompt open with raw YAML frontmatter?
            system_starts_with_frontmatter: /^---[ \t]*\r?\n/.test(system),
            system_chars: system.length,
            // sha256 of the UTF-8 bytes of the full system prompt (the same
            // bytes as `<systemDir>/<seq>.txt`).
            system_sha256: "sha256:" + crypto.createHash("sha256").update(system, "utf8").digest("hex"),
            user_chars: user.length,
            system_head: system.slice(0, 160),
            user_head: user.slice(0, 240),
        });

        let reply;
        if (toolNames.length === 0) {
            const isTitle = /generate a title/i.test(user);
            reply = { text: isTitle ? "Canary session" : `ack (${LABEL}). REQTOKEN:${reqtok}`, calls: [], note: isTitle ? "title" : "text-only request" };
        } else if (klass === "orchestrator") {
            reply = orchestratorReply({ messages, reqtok, model });
        } else if (klass === "leaf") {
            reply = leafReply({ messages, seat, leafToken, reqtok, turn });
        } else {
            reply = { text: `commit-review completed (${LABEL}). REQTOKEN:${reqtok}`, calls: [], note: "root session ack" };
        }

        let barrierInfo = null;
        if (klass === "leaf" && seat && turn === 0) {
            barrierInfo = await barrier.pass(seat, reqtok);
        }
        await sleep(settings.turnDelayMs);
        if (res.writableEnded || res.destroyed) {
            log({ ev: "response", seq: mySeq, reqtok, status: "aborted", barrier: barrierInfo });
            return;
        }
        const hasCalls = !!(reply.calls && reply.calls.length);
        // Every reply carries its per-request token, tool-call replies included
        // (a short text part ahead of the tool calls), so the echo can be
        // checked on the runtime side too (assistant text parts in exports).
        const echo = `REQTOKEN:${reqtok}`;
        const out = { model, stream, text: hasCalls ? echo : reply.text, calls: reply.calls, reqtok };
        if (stream) {
            const base = { id: `chatcmpl-${reqtok}`, object: "chat.completion.chunk", model: model ?? "mock", choices: [] };
            const chunk = (delta, finish_reason) =>
                res.write(
                    "data: " +
                        JSON.stringify({ ...base, created: Math.floor(Date.now() / 1000), choices: [{ index: 0, delta, finish_reason }] }) +
                        "\n\n",
                );
            chunk({ role: "assistant", content: "" }, null);
            chunk({ content: out.text ?? "" }, null);
            if (hasCalls) {
                out.calls.forEach((call, index) => {
                    chunk(
                        {
                            tool_calls: [{ index, id: `call_${reqtok}_${index}`, type: "function", function: { name: call.name, arguments: "" } }],
                        },
                        null,
                    );
                    chunk({ tool_calls: [{ index, function: { arguments: JSON.stringify(call.args) } }] }, null);
                });
                chunk({}, "tool_calls");
            } else {
                chunk({}, "stop");
            }
            res.write("data: [DONE]\n\n");
            res.end();
        } else {
            const message = hasCalls
                ? {
                      role: "assistant",
                      content: out.text,
                      tool_calls: out.calls.map((call, index) => ({
                          id: `call_${reqtok}_${index}`,
                          type: "function",
                          function: { name: call.name, arguments: JSON.stringify(call.args) },
                      })),
                  }
                : { role: "assistant", content: out.text ?? "" };
            const data = JSON.stringify({
                id: `chatcmpl-${reqtok}`,
                object: "chat.completion",
                model: model ?? "mock",
                created: Math.floor(Date.now() / 1000),
                choices: [{ index: 0, message, finish_reason: hasCalls ? "tool_calls" : "stop" }],
            });
            res.writeHead(200, { "Content-Type": "application/json", "Content-Length": Buffer.byteLength(data) });
            res.end(data);
        }
        log({
            ev: "response",
            seq: mySeq,
            reqtok,
            status: "sent",
            finish: hasCalls ? "tool_calls" : "stop",
            calls: (out.calls || []).map((call) => ({
                name: call.name,
                subagent_type: (call.args && call.args.subagent_type) || null,
                command: (call.args && call.args.command) || null,
                filePath: (call.args && call.args.filePath) || null,
            })),
            dispatch: reply.dispatch || null,
            tool_ok: reply.toolOk,
            tool_result_head: reply.toolResultHead,
            note: reply.note || null,
            echo,
            text_chars: out.text ? out.text.length : 0,
            text_head: out.text ? out.text.slice(0, 500) : null,
            barrier: barrierInfo,
        });
    }

    const server = http.createServer((req, res) => {
        let raw = "";
        req.on("data", (chunk) => {
            raw += chunk;
        });
        req.on("end", () => {
            void (async () => {
                const url = new URL(req.url, "http://127.0.0.1");
                if (req.method === "GET" && (url.pathname === "/healthz" || url.pathname === "/health")) {
                    res.writeHead(200, { "Content-Type": "text/plain" });
                    res.end("ok\n");
                    return;
                }
                if (req.method === "GET" && url.pathname === "/v1/models") {
                    const data = JSON.stringify({
                        object: "list",
                        data: MODELS.map((id) => ({ id, object: "model", created: 0, owned_by: "review-roster-canary" })),
                    });
                    res.writeHead(200, { "Content-Type": "application/json", "Content-Length": Buffer.byteLength(data) });
                    res.end(data);
                    return;
                }
                if (req.method === "POST" && url.pathname.endsWith("/chat/completions")) {
                    let body;
                    try {
                        body = JSON.parse(raw);
                    } catch {
                        log({ ev: "error", kind: "unparseable body", bytes: raw.length });
                        res.writeHead(400, { "Content-Type": "application/json" });
                        res.end(JSON.stringify({ error: { message: "unparseable JSON body" } }));
                        return;
                    }
                    await chat(body, res);
                    return;
                }
                log({ ev: "error", kind: "unknown route", method: req.method, path: url.pathname });
                res.writeHead(404, { "Content-Type": "application/json" });
                res.end(JSON.stringify({ error: { message: `unknown route ${req.method} ${url.pathname}` } }));
            })().catch((error) => {
                log({ ev: "error", kind: "handler", message: String((error && error.stack) || error) });
                if (!res.headersSent) res.writeHead(500, { "Content-Type": "application/json" });
                res.end(JSON.stringify({ error: { message: String((error && error.message) || error) } }));
            });
        });
    });

    await new Promise((resolve) => server.listen(settings.port, "127.0.0.1", resolve));
    const port = server.address().port;
    return {
        server,
        port,
        barrier,
        log,
        setLogPath(file) {
            logPath = file;
        },
        close() {
            return new Promise((resolve) => {
                server.closeAllConnections?.();
                server.close(() => resolve());
            });
        },
    };
}

// CLI: `node mock-llm-server.mjs --port 0 --log <file>` prints `MOCK_PORT=<n>`
// on stdout once listening.
if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
    const opts = parseArgs(process.argv.slice(2));
    const mock = await startMock(opts);
    process.stdout.write(`MOCK_PORT=${mock.port}\n`);
    mock.log({ ev: "ready", port: mock.port, barrier_seats: opts.barrierSeats, barrier_timeout_ms: opts.barrierTimeoutMs, label: LABEL });
}
