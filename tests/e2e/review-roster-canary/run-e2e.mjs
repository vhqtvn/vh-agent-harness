#!/usr/bin/env node
// Review-roster canary driver — evidence label: "scripted model, real runtime".
//
// Runs the REAL OpenCode runtime (pinned tag, see Dockerfile) against the
// scripted model (mock-llm-server.mjs) on a fixture rendered by the harness
// built from THIS tree, and asserts the review-roster MECHANICS:
//
//   O1  declared seats are dispatched by FULL agent ID, with distinct sessions
//   O2  each seat runs on its own bound model; an unresolved seat inherits the
//       calling session's model (session-model fallback). The root session is
//       started on a model DIFFERENT from the configured default, so that is
//       told apart from falling back to the default (see DEFAULT_MODEL below)
//   O3  the seat prompt is delivered and every result is attributed to the
//       seat it was requested from (no collision between same-suffix ids);
//       no seat's system prompt opens with raw YAML frontmatter
//   O4  the two same-suffix seats overlap in time (parallel dispatch)
//   O5  every declared seat receives the SAME system prompt as the shipped
//       seat, byte for byte apart from the runtime's one model-identification
//       line (the seats run on different models by design — see O2)
//   O6  with no declared seat the generated body-only leaf prompt is
//       retained as it is — never removed, quiet, doctor HEALTHY, diff
//       clean — and `update --dry-run` says so once (retention scenario)
//   O7  a dormant copy is not refreshed; re-declaring the seats refreshes
//       it from the live leaf prompt without a foreign-file refusal, and
//       every seat receives the same system prompt again (O5 re-run on the
//       re-declared fixture — retention scenario)
//   N1  a seat with no registered agent block is never silently reviewed
//   N2  a membership-inconsistent compiled artifact is refused by the
//       reference loader/doctor before dispatch, and on the live path the
//       artifact reaches the orchestrator intact and a refusal propagates with
//       zero dispatch — that refusal is SCRIPTED by the mock (see N2-label)
//   N3  disclosure of the fallback seat (observation only — see README)
//
// Two modes share this file:
//   host (default)       build image if needed, `make build` (a REQUIRED check,
//                        S0-build: a failed build stops the run before any
//                        fixture is rendered, even when a stale bin/ exists),
//                        render the fixture with ./bin/vh-agent-harness, run
//                        the container, assert the evidence, write receipt.md,
//                        exit non-zero on any required check that is not proven
//                        and on any required check that is MISSING (the
//                        required set is a fixed list, never emergent).
//   collect (container)  `node /suite/run-e2e.mjs collect --scenario <name>`:
//                        start the mock on 127.0.0.1, run
//                        `opencode run --format json --model mock/session-model
//                        --command commit-review`,
//                        export the sessions, write everything to /work/out.
//
// Usage (host):
//   node tests/e2e/review-roster-canary/run-e2e.mjs [--skip-build]
//     [--only main,n1,n2,retention] [--barrier-ms 20000] [--rebuild-image]
//   --skip-build  reuse the existing bin/vh-agent-harness instead of building
//                 it: no build runs, so the run is NOT bound to the tree by a
//                 build — the receipt says REUSED and S0-build is informational.
//   env CANARY_RUNS_DIR=<dir>  relocate the run root (default
//                               tmp/agent-runs/review-roster-canary/runs);
//                               must resolve INSIDE the repo (repo-scoped tmp/).

import { spawn, spawnSync } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const HERE = path.dirname(fileURLToPath(import.meta.url));
const mockMod = await import(pathToFileURL(path.join(HERE, "mock-llm-server.mjs")).href);
const { LABEL, MODELS, extractJson } = mockMod;

const REPO = path.resolve(HERE, "..", "..", "..");
const HARNESS = path.join(REPO, "bin", "vh-agent-harness");
// Fixtures and evidence live under the repo-scoped tmp/ tree (never /tmp).
// CANARY_RUNS_DIR (repo-relative or absolute) relocates the run root.
const RUNS_ROOT = path.resolve(REPO, process.env.CANARY_RUNS_DIR ?? "tmp/agent-runs/review-roster-canary/runs");

// The OpenCode pin has ONE source: the Dockerfile's ARG lines. The image tag and
// every version/sha assertion below are derived from it, so a pin bump is a
// Dockerfile edit alone (version + asset sha256 together), never a third
// constant here that can drift.
function dockerfileArg(name) {
    const text = fs.readFileSync(path.join(HERE, "Dockerfile"), "utf8");
    const m = new RegExp(`^ARG ${name}=(.+)$`, "m").exec(text);
    if (!m) throw new Error(`the Dockerfile carries no "ARG ${name}=" line`);
    return m[1].trim();
}
export const OPENCODE_VERSION = dockerfileArg("OPENCODE_VERSION");
export const OPENCODE_ASSET_SHA256 = dockerfileArg("OPENCODE_ASSET_SHA256");
export const IMAGE_TAG = `review-roster-canary-opencode:${OPENCODE_VERSION}`;

export const SEAT = {
    fallback: "commit-reviewer-a", // shipped seat, deliberately left unresolved
    sec: "commit-reviewer-sec-audit", // declared seat
    perf: "commit-reviewer-perf-audit", // declared seat (same last segment `-audit`)
};
const ORCHESTRATOR = "commit-reviewer";
const PROVIDER = "mock";
// The leaf prompt: the single source of truth (a shipped agent file, loaded
// by OpenCode as an agent) and the body-only copy the harness derives from it
// for every DECLARED seat. OpenCode substitutes a `{file:}` prompt reference
// with the RAW file, so a declared block pointed at the agent file would
// receive its YAML frontmatter too; pointed at the body-only copy it receives
// exactly what a file-loaded seat receives. O5 asserts that on the wire.
const LEAF_SOURCE_REL = ".opencode/agents/commit-reviewer-a.md";
const LEAF_PROMPT_REL = ".opencode/config/commit-reviewer-leaf-prompt.md";
// TWO distinct models for the agents that carry no `model` key (the
// orchestrator and the fallback seat), so that "inherits the calling session's
// model" (A) is distinguishable from "falls back to the configured default" (B):
//   DEFAULT_MODEL  the configured default (`model:` in OPENCODE_CONFIG_CONTENT)
//   SESSION_MODEL  the model `opencode run --model` starts the root session on
// Under B every model-less agent would run on DEFAULT_MODEL and O2 FAILS. With
// ONE model in both roles the two behaviors produce the same wire model, which
// is why the suite does not do that.
const DEFAULT_MODEL = "default-model";
const SESSION_MODEL = "session-model";
// Model id as it appears ON THE WIRE (`model` field of the request): bare, no provider prefix.
const SEAT_MODEL = { [SEAT.sec]: "sec-model", [SEAT.perf]: "perf-model", [SEAT.fallback]: SESSION_MODEL };
// SYNC NOTE: EXPECTED_SEATS is a SNAPSHOT of the registered seat set the
// fixture must compile — the five SHIPPED seats plus the two seats DECLARATION
// (below) adds; S3-update asserts it as a set and as "3 active of 7
// registered". The shipped seats are defined by the shipped base roster
// `templates/core/.opencode/config/review-tiers.json` (`tiers[].leaves`;
// mirrored by REGISTERED_LEAVES in `templates/core/.opencode/sys-scripts/
// tier_cascade.py` and legacyRegisteredLeaves in
// `internal/resolver/roster_artifact.go`). If that registry changes, update
// this list AND the "7 registered" expectation in S3-update together.
const EXPECTED_SEATS = [
    "commit-reviewer-a",
    "commit-reviewer-b",
    "commit-reviewer-c",
    "commit-reviewer-d",
    "commit-reviewer-e",
    SEAT.sec,
    SEAT.perf,
];
const DECLARATION = {
    reviewers: {
        // Deactivate three shipped generalists so the active set is exactly
        // a (fallback) + the two declared seats.
        "commit-reviewer-b": { active: false },
        "commit-reviewer-c": { active: false },
        "commit-reviewer-d": { active: false },
        [SEAT.sec]: { role: "r1_redundant", lens: "block_finder", order: 20, alias: "sec-audit" },
        [SEAT.perf]: { role: "r1_redundant", lens: "block_finder", order: 30, alias: "perf-audit" },
    },
};
const REVIEW_ARGS = "Feature summary: scripted canary slice. Exact file list: src/app.py";
const SUITE_FILES = [
    "tests/e2e/review-roster-canary/Dockerfile",
    "tests/e2e/review-roster-canary/mock-llm-server.mjs",
    "tests/e2e/review-roster-canary/run-e2e.mjs",
    "tests/e2e/review-roster-canary/README.md",
    "Makefile",
    "README.agent.md",
];
// The working-tree paths that PRODUCE bin/vh-agent-harness (the embed roots and
// the build inputs). Their `git status --porcelain` lines are recorded beside
// the suite files so the receipt binds the tree the binary was built from.
const BUILD_INPUT_PATHS = ["Makefile", "go.mod", "go.sum", "corpus.go", "core_manifest.go", "cmd", "internal", "templates"];

const SCENARIOS = ["smoke", "main", "n1", "n2", "retention"];
// The FIXED set of required check ids. The required count is asserted against
// this list (S6-required-coverage), never taken from whatever happened to run:
// an expected id that is missing fails the run, and so does a required check
// outside the list (a renamed or mistyped id).
const REQUIRED_CHECKS = {
    always: ["S0-build", "S1-image", "S2a-mock-direct", "S2b-barrier-timeout", "S6-required-coverage"],
    smoke: ["S2c-runtime-smoke"],
    main: ["S3-install[main]", "S3-update[main]", "S3-agent-blocks[main]", "S3-doctor[main]", "O1", "O2", "O3", "O4", "O5"],
    n1: ["S3-install[n1]", "S3-update[n1]", "S3-agent-blocks[n1]", "S3-doctor[n1]", "N1"],
    n2: ["S3-install[n2]", "S3-update[n2]", "S3-agent-blocks[n2]", "S3-doctor[n2]", "N2"],
    retention: ["S3-install[retention]", "S3-update[retention]", "S3-agent-blocks[retention]", "S3-doctor[retention]", "O6", "O7"],
};

// Required ids for one invocation: the always-set (S0-build only when a build
// actually runs) plus the selected scenarios' ids.
function expectedRequiredIds(opts) {
    const selected = SCENARIOS.filter((n) => !opts.only || opts.only.includes(n));
    return [...REQUIRED_CHECKS.always.filter((id) => id !== "S0-build" || !opts.skipBuild), ...selected.flatMap((n) => REQUIRED_CHECKS[n])];
}

// README.md → "The required set is fixed" carries one table row per group of
// REQUIRED_CHECKS: `| `<group>` | `<id>`, `<id>`, … | <count> |`. That table
// is a COPY of the constant; S6-required-coverage compares the two id by id,
// so the documentation cannot drift from the driver unnoticed. Rows whose
// first cell is not a group of REQUIRED_CHECKS are ignored (other tables).
function readmeInventoryMatches() {
    const inv = {};
    for (const line of fs.readFileSync(path.join(HERE, "README.md"), "utf8").split("\n")) {
        const m = /^\| `([\w-]+)` \| (.+?) \| (\d+) \|$/.exec(line.trim());
        if (!m || !(m[1] in REQUIRED_CHECKS)) continue;
        inv[m[1]] = { ids: [...m[2].matchAll(/`([^`]+)`/g)].map((x) => x[1]), count: Number(m[3]) };
    }
    const groups = Object.keys(REQUIRED_CHECKS);
    const same = groups.length === Object.keys(inv).length && groups.every((g) => inv[g] && inv[g].count === REQUIRED_CHECKS[g].length && JSON.stringify(inv[g].ids) === JSON.stringify(REQUIRED_CHECKS[g]));
    return { same, inv };
}

// ── small helpers ──────────────────────────────────────────────────────────

function trim(text, n) {
    const s = String(text ?? "");
    return s.length > n ? s.slice(0, n) + "…" : s;
}

function tailLines(text, n) {
    return String(text ?? "")
        .split("\n")
        .filter((line) => line.trim())
        .slice(-n)
        .map((line) => oneLine(line, 240))
        .join(" | ");
}

// `git status --porcelain --untracked-files=all -- <paths>`: one line per
// uncommitted path (" M path", "?? path"); [] when every path is clean.
function gitStatusPorcelain(paths) {
    const r = spawnSync("git", ["status", "--porcelain", "--untracked-files=all", "--", ...paths], { cwd: REPO, encoding: "utf8" });
    if (r.status !== 0) throw new Error(`git status --porcelain failed: ${oneLine(r.stderr, 200)}`);
    return r.stdout.split("\n").filter(Boolean);
}

function oneLine(text, n = 200) {
    return trim(
        String(text ?? "")
            .replace(/\s+/g, " ")
            .trim(),
        n,
    );
}

function stamp() {
    return new Date().toISOString().replace(/[-:]/g, "").replace(/\.\d+Z$/, "Z");
}

function readJson(file) {
    try {
        return JSON.parse(fs.readFileSync(file, "utf8"));
    } catch {
        return null;
    }
}

function readJsonl(file) {
    if (!fs.existsSync(file)) return [];
    return fs.readFileSync(file, "utf8")
        .split("\n")
        .filter(Boolean)
        .map((line) => {
            try {
                return JSON.parse(line);
            } catch {
                return { ev: "unparseable", line };
            }
        });
}

function sha256(file) {
    return "sha256:" + crypto.createHash("sha256").update(fs.readFileSync(file)).digest("hex");
}

function firstMeaningful(text) {
    const lines = String(text ?? "").split("\n").map((line) => line.trimEnd());
    const preferred =
        lines.find((line) => /^result: (HEALTHY|UNHEALTHY)/.test(line)) ??
        lines.find((line) => /^\[collect:/.test(line)) ??
        lines.find((line) => /HEALTHY|seam applied|review roster: compiled|=> |^error|Error|FAIL|PASS|Unknown|not found/i.test(line));
    return oneLine(preferred ?? lines.find((line) => line.trim()) ?? "(no output)");
}

// spawnSync wrapper that records a receipt step.
function run(steps, label, cmd, args, opts = {}) {
    const { cwd, env, timeout = 180000, record = true, maxBuffer = 128 * 1024 * 1024 } = opts;
    const t0 = Date.now();
    const r = spawnSync(cmd, args, { cwd, env, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"], timeout, maxBuffer });
    const ms = Date.now() - t0;
    const exit = r.status === null ? `signal:${r.signal ?? "?"}` : r.status;
    const step = { label, command: [cmd, ...args].join(" "), exit, ms, outcome: firstMeaningful((r.stdout ?? "") + (r.stderr ?? "")) };
    if (record) steps.push(step);
    return { ...r, step, ms, exit };
}

// Locate the object member `"key": { … }` in JSONC text (string/comment
// aware brace scan). Used to read agent blocks and to apply the N1 tamper.
function locateJsonObjectMember(text, key) {
    const matches = [...text.matchAll(new RegExp(`"${key}"\\s*:\\s*\\{`, "g"))];
    if (matches.length !== 1) throw new Error(`expected exactly one object member "${key}", found ${matches.length}`);
    const m = matches[0];
    const open = m.index + m[0].length - 1;
    let depth = 0;
    let inString = false;
    let escaped = false;
    let inLine = false;
    let inBlock = false;
    let close = -1;
    for (let i = open; i < text.length && close < 0; i++) {
        const ch = text[i];
        const next = text[i + 1];
        if (inLine) {
            if (ch === "\n") inLine = false;
            continue;
        }
        if (inBlock) {
            if (ch === "*" && next === "/") {
                inBlock = false;
                i++;
            }
            continue;
        }
        if (inString) {
            if (escaped) escaped = false;
            else if (ch === "\\") escaped = true;
            else if (ch === '"') inString = false;
            continue;
        }
        if (ch === "/" && next === "/") {
            inLine = true;
            i++;
            continue;
        }
        if (ch === "/" && next === "*") {
            inBlock = true;
            i++;
            continue;
        }
        if (ch === '"') inString = true;
        else if (ch === "{") depth++;
        else if (ch === "}") {
            depth--;
            if (depth === 0) close = i;
        }
    }
    if (close < 0) throw new Error("unbalanced braces");
    let start = m.index;
    let end = close + 1;
    const after = /^\s*,/.exec(text.slice(end));
    if (after) end += after[0].length;
    else {
        const before = /,\s*$/.exec(text.slice(0, start));
        if (before) start -= before[0].length;
    }
    return { start, end, text: text.slice(start, end) };
}

// ── check registry ─────────────────────────────────────────────────────────

function addCheck(ctx, id, name, status, evidence = [], severity = "required") {
    const entry = { id, name, status, severity, evidence: evidence.map((line) => String(line)) };
    const prior = ctx.checks.findIndex((c) => c.id === id);
    if (prior >= 0) ctx.checks[prior] = entry;
    else ctx.checks.push(entry);
    const mark = { proven: "PROVEN", failed: "FAILED", skipped: "SKIPPED", "not-demonstrated": "NOT DEMONSTRATED", observed: "OBSERVED" }[status] ?? status;
    process.stdout.write(`  [${mark}] ${id} — ${name}\n`);
    for (const line of entry.evidence.slice(0, 6)) process.stdout.write(`      · ${oneLine(line, 220)}\n`);
    return entry;
}

// Evaluate a list of named sub-assertions; the check is proven only when all pass.
function decide(ctx, id, name, subs, severity = "required") {
    const evidence = subs.map((s) => `${s.ok ? "PASS" : "FAIL"} ${s.name}${s.detail ? ` — ${s.detail}` : ""}`);
    const proven = subs.every((s) => s.ok);
    return addCheck(ctx, id, name, proven ? "proven" : "failed", evidence, severity);
}

// ═══════════════════════════════════════════════════════════════════════════
// HOST: fixture rendering with the harness built from this tree
// ═══════════════════════════════════════════════════════════════════════════

// Is the generated leaf prompt exactly the rendered leaf prompt's BODY — the
// tail behind the file's leading `---` frontmatter block, nothing more and
// nothing less? Checked from the ends, with no re-implementation of the
// stripper: the leaf prompt must END with the generated text, what was
// removed must be a block that closes with `---`, and the generated text must
// not itself open with a fence (under-stripping).
function leafPromptTail(root) {
    const genPath = path.join(root, LEAF_PROMPT_REL);
    if (!fs.existsSync(genPath)) return { ok: false, detail: `${LEAF_PROMPT_REL} is absent` };
    const gen = fs.readFileSync(genPath, "utf8");
    const raw = fs.readFileSync(path.join(root, LEAF_SOURCE_REL), "utf8");
    const removed = raw.slice(0, raw.length - gen.length);
    const ok = raw.endsWith(gen) && /^---[ \t]*\r?\n/.test(raw) && !gen.startsWith("---") && removed.trimEnd().endsWith("---") && gen.trim().length > 0;
    return {
        ok,
        detail: ok
            ? `${gen.length} chars = the ${raw.length}-char ${LEAF_SOURCE_REL} minus its ${removed.length}-char frontmatter block`
            : `generated ${gen.length} chars, leaf ${raw.length} chars: leaf ends with generated=${raw.endsWith(gen)}, removed block closes with ---=${removed.trimEnd().endsWith("---")}, generated opens with a fence=${gen.startsWith("---")}`,
    };
}

function renderFixture(ctx, dir, name) {
    const { steps } = ctx;
    const fixture = path.join(dir, "fixture");
    const home = path.join(dir, "home");
    if (!fixture.startsWith(RUNS_ROOT)) throw new Error(`fixture must live under ${RUNS_ROOT}`);
    const harnessEnv = {
        ...process.env,
        XDG_CONFIG_HOME: path.join(home, ".config"),
        XDG_DATA_HOME: path.join(home, ".local", "share"),
        XDG_STATE_HOME: path.join(home, ".local", "state"),
        XDG_CACHE_HOME: path.join(home, ".cache"),
    };
    // The fixture's git identity is fenced: no host/global config is read.
    const gitEnv = { ...process.env, GIT_CONFIG_GLOBAL: "/dev/null", GIT_CONFIG_NOSYSTEM: "1", GIT_CONFIG_SYSTEM: "/dev/null" };
    const git = (...args) =>
        run(steps, `S3-git[${name}]`, "git", ["-c", "user.email=canary@example.invalid", "-c", "user.name=canary", "-c", "commit.gpgsign=false", ...args], {
            cwd: fixture,
            env: gitEnv,
            record: false,
        });

    fs.rmSync(dir, { recursive: true, force: true });
    fs.mkdirSync(path.join(fixture, "src"), { recursive: true });
    fs.writeFileSync(path.join(fixture, "README.md"), "# canary fixture\n\nA minimal project for the review-roster canary.\n");
    fs.writeFileSync(path.join(fixture, "src", "app.py"), "def add(a, b):\n    return a + b\n");
    git("init", "-q", "-b", "main");
    git("add", ".");
    git("commit", "-q", "-m", "feat: initial project");
    fs.writeFileSync(path.join(fixture, "src", "app.py"), "def add(a, b):\n    return a + b\n\n\ndef sub(a, b):\n    return a - b\n");
    git("add", ".");
    git("commit", "-q", "-m", "feat: add sub");
    // The review target: a staged, uncommitted CODE change (not docs-only, so
    // the lightweight doc path does not apply).
    fs.writeFileSync(
        path.join(fixture, "src", "app.py"),
        "def add(a, b):\n    return a + b\n\n\ndef sub(a, b):\n    return a - b\n\n\ndef mul(a, b):\n    return a * b\n",
    );
    git("add", "src/app.py");
    const commits = spawnSync("git", ["rev-list", "--count", "HEAD"], { cwd: fixture, env: gitEnv, encoding: "utf8" }).stdout.trim();
    const fixtureHead = spawnSync("git", ["rev-parse", "HEAD"], { cwd: fixture, env: gitEnv, encoding: "utf8" }).stdout.trim();
    steps.push({
        label: `S3-git[${name}]`,
        command: "git init -b main && git add . && git commit -q -m 'feat: initial project' && … && git add src/app.py   (in the fixture, fenced identity)",
        exit: Number(commits) >= 2 ? 0 : 1,
        ms: 0,
        outcome: `${commits} commit(s); HEAD ${fixtureHead.slice(0, 12)}; one staged change in src/app.py is the review target`,
    });

    // 1. Install the harness (frozen full recipe) into the fixture.
    const install = run(steps, `S3-install[${name}]`, HARNESS, ["install", "--target", fixture, "--name", "Canary Fixture", "--slug", "canary-fixture"], {
        cwd: REPO,
        env: harnessEnv,
    });

    // 2. Profile: select the roster capability and set an explicit mode.
    const profilePath = path.join(fixture, ".vh-agent-harness", "vh-harness-profile.yml");
    let profile = fs.readFileSync(profilePath, "utf8");
    {
        const lines = profile.split("\n");
        const idx = lines.indexOf("capabilities:");
        if (idx < 0) throw new Error("no capabilities: key in the rendered profile");
        let last = idx;
        for (let i = idx + 1; i < lines.length && (lines[i].startsWith("  - ") || lines[i].startsWith("  #") || lines[i].trim() === ""); i++) {
            if (lines[i].startsWith("  - ")) last = i;
        }
        lines.splice(last + 1, 0, "  - core/review-roster");
        profile = lines.join("\n");
        if (!/^review_roster:/m.test(profile)) profile += "\nreview_roster:\n  mode: repo-only\n";
        fs.writeFileSync(profilePath, profile);
    }

    // 3. Declaration (never seeded by the harness) and model selectors.
    fs.mkdirSync(path.join(fixture, ".opencode", "repo-configs"), { recursive: true });
    fs.writeFileSync(path.join(fixture, ".opencode", "repo-configs", "review-roster.json"), JSON.stringify(DECLARATION, null, 4) + "\n");
    const bound = { [SEAT.sec]: `mock/${SEAT_MODEL[SEAT.sec]}`, [SEAT.perf]: `mock/${SEAT_MODEL[SEAT.perf]}` };
    const selDir = path.join(fixture, ".local", "config", "agent-model");
    fs.mkdirSync(selDir, { recursive: true });
    // The declared seats' selectors are NOT seeded by the harness (with the
    // fallback selected `update` seeds nothing for them), so they are always
    // created here; the shipped ids come from the rendered config.
    const ids = new Set([
        ...[...fs.readFileSync(path.join(fixture, "opencode.jsonc"), "utf8").matchAll(/\{file:\.\/\.local\/config\/agent-model\/([A-Za-z0-9_-]+)\}/g)].map((m) => m[1]),
        SEAT.sec,
        SEAT.perf,
    ]);
    for (const id of ids) {
        const value = id in bound ? `${bound[id]}\n` : id === SEAT.fallback ? "" : "mock/generic-model\n";
        fs.writeFileSync(path.join(selDir, id), value);
    }

    // 4. Compile + render, then the pre-dispatch health check.
    const update = run(steps, `S3-update[${name}]`, HARNESS, ["update", "--target", fixture], { cwd: REPO, env: harnessEnv });
    const doctor = run(steps, `S3-doctor[${name}]`, HARNESS, ["doctor", "--target", fixture], { cwd: REPO, env: harnessEnv });

    // 5. Fenced user-level OpenCode config: doctor's subagent-depth check and
    //    the runtime both read it; the rendered project config stays byte-exact.
    fs.mkdirSync(path.join(home, ".config", "opencode"), { recursive: true });
    fs.writeFileSync(
        path.join(home, ".config", "opencode", "opencode.json"),
        JSON.stringify({ $schema: "https://opencode.ai/config.json", subagent_depth: 6 }, null, 2) + "\n",
    );

    // ── assertions on the rendered fixture ──
    const artifactPath = path.join(fixture, ".opencode", "config", "effective-review-roster.json");
    const artifact = readJson(artifactPath);
    const jsonc = fs.readFileSync(path.join(fixture, "opencode.jsonc"), "utf8");
    let members = {};
    try {
        members = Object.fromEntries([ORCHESTRATOR, SEAT.fallback, SEAT.sec, SEAT.perf].map((id) => [id, locateJsonObjectMember(jsonc, id).text]));
    } catch (error) {
        members = { error: String(error && error.message) };
    }
    const selector = (id) => (fs.existsSync(path.join(selDir, id)) ? fs.readFileSync(path.join(selDir, id), "utf8") : null);

    decide(
        ctx,
        `S3-install[${name}]`,
        "the harness from this tree installs into the fixture",
        [
            { ok: install.exit === 0, name: "install exit 0", detail: oneLine(install.step.outcome, 120) },
            { ok: /seam applied \d+ file/.test(install.stdout), name: "seam applied", detail: (install.stdout.match(/seam applied \d+ file[^)]*\)?/) || [""])[0] },
        ],
    );
    decide(
        ctx,
        `S3-update[${name}]`,
        "the declaration compiles to the expected roster",
        [
            { ok: update.exit === 0, name: "update exit 0" },
            { ok: /review roster: compiled/.test(update.stdout), name: "roster compiled" },
            { ok: /3 active of 7 registered seat\(s\)/.test(update.stdout), name: "3 active of 7 registered", detail: oneLine((update.stdout.match(/3 active of 7 registered seat\(s\)[^\n]*/) || [""])[0], 160) },
            {
                ok: !!artifact && artifact.roster?.compiled === true && artifact.roster?.mode === "repo-only" && artifact.roster?.session_model_fallback === true,
                name: "artifact: compiled, mode repo-only, session_model_fallback",
                detail: artifact ? `compiled=${artifact.roster?.compiled} mode=${artifact.roster?.mode} fallback=${artifact.roster?.session_model_fallback}` : "artifact unreadable",
            },
            {
                ok: !!artifact && JSON.stringify([...(artifact.roster?.seats ?? [])].map((s) => s.id).sort()) === JSON.stringify([...EXPECTED_SEATS].sort()),
                name: "artifact: registered seats (as a set; the compiler orders them by `order`)",
                detail: artifact ? artifact.roster?.seats?.map((s) => s.id).join(",") : "artifact unreadable",
            },
            {
                ok: !!artifact && JSON.stringify(artifact.roster?.seats?.filter((s) => s.active).map((s) => s.id)) === JSON.stringify([SEAT.fallback, SEAT.sec, SEAT.perf]),
                name: "artifact: active seats = a, sec-audit, perf-audit",
                detail: artifact ? artifact.roster?.seats?.filter((s) => s.active).map((s) => s.id).join(",") : "artifact unreadable",
            },
            {
                ok: !!artifact && [SEAT.sec, SEAT.perf].every((id) => artifact.roster?.seats?.find((s) => s.id === id)?.model?.binding === "selector"),
                name: "artifact: declared seats bind their selector",
                detail: artifact ? [SEAT.sec, SEAT.perf].map((id) => `${id}=${artifact.roster?.seats?.find((s) => s.id === id)?.model?.binding}`).join(" ") : "",
            },
            {
                ok: !!artifact && artifact.roster?.seats?.find((s) => s.id === SEAT.fallback)?.model?.binding === "unresolved",
                name: "artifact: commit-reviewer-a is unresolved",
                detail: artifact ? `a=${artifact.roster?.seats?.find((s) => s.id === SEAT.fallback)?.model?.binding}` : "",
            },
            {
                ok: !!artifact && JSON.stringify(artifact.roster?.seats?.filter((s) => s.declared).map((s) => s.id).sort()) === JSON.stringify([SEAT.sec, SEAT.perf].sort()),
                name: "artifact: exactly the two seats are declared",
                detail: artifact ? artifact.roster?.seats?.filter((s) => s.declared).map((s) => s.id).join(",") : "",
            },
        ],
    );
    decide(
        ctx,
        `S3-agent-blocks[${name}]`,
        "opencode.jsonc registers the declared seats and their model bindings",
        [
            { ok: !members.error, name: "agent blocks located", detail: members.error ?? "" },
            {
                ok: !members.error && new RegExp(`"model"\\s*:\\s*"\\{file:\\./\\.local/config/agent-model/${SEAT.sec}\\}"`).test(members[SEAT.sec]),
                name: `${SEAT.sec} model = {file:./.local/config/agent-model/${SEAT.sec}}`,
            },
            {
                ok: !members.error && new RegExp(`"model"\\s*:\\s*"\\{file:\\./\\.local/config/agent-model/${SEAT.perf}\\}"`).test(members[SEAT.perf]),
                name: `${SEAT.perf} model = {file:./.local/config/agent-model/${SEAT.perf}}`,
            },
            {
                ok: !members.error && /"prompt"\s*:\s*"\{file:\.opencode\/config\/commit-reviewer-leaf-prompt\.md\}"/.test(members[SEAT.sec]),
                name: `${SEAT.sec} runs the generated body-only leaf prompt`,
            },
            {
                ok: !members.error && /"prompt"\s*:\s*"\{file:\.opencode\/config\/commit-reviewer-leaf-prompt\.md\}"/.test(members[SEAT.perf]),
                name: `${SEAT.perf} runs the generated body-only leaf prompt`,
            },
            {
                // Neither declared seat references the agent file itself: a
                // `{file:}` reference to it would deliver the raw frontmatter.
                ok: !members.error && ![SEAT.sec, SEAT.perf].some((id) => members[id].includes(LEAF_SOURCE_REL)),
                name: `no declared seat references ${LEAF_SOURCE_REL} directly`,
            },
            (() => {
                const tail = members.error ? { ok: false, detail: members.error } : leafPromptTail(fixture);
                return { ok: tail.ok, name: "the generated leaf prompt is the rendered leaf prompt's body (the tail behind its frontmatter)", detail: tail.detail };
            })(),
            { ok: !members.error && !/\n\s*"model"\s*:/.test(members[SEAT.fallback]), name: `${SEAT.fallback} carries NO model key (inherits the session model)` },
            { ok: !members.error && !/\n\s*"model"\s*:/.test(members[ORCHESTRATOR]), name: `${ORCHESTRATOR} carries NO model key` },
            {
                ok: !members.error && new RegExp(`"${SEAT.sec}"\\s*:\\s*"allow"`).test(members[ORCHESTRATOR]) && new RegExp(`"${SEAT.perf}"\\s*:\\s*"allow"`).test(members[ORCHESTRATOR]),
                name: "orchestrator task permission allows both declared seats",
            },
            { ok: selector(SEAT.sec) === `mock/${SEAT_MODEL[SEAT.sec]}\n`, name: `selector ${SEAT.sec} = mock/${SEAT_MODEL[SEAT.sec]}`, detail: JSON.stringify(selector(SEAT.sec)) },
            { ok: selector(SEAT.perf) === `mock/${SEAT_MODEL[SEAT.perf]}\n`, name: `selector ${SEAT.perf} = mock/${SEAT_MODEL[SEAT.perf]}`, detail: JSON.stringify(selector(SEAT.perf)) },
            { ok: selector(SEAT.fallback) === "", name: `selector ${SEAT.fallback} is EMPTY`, detail: JSON.stringify(selector(SEAT.fallback)) },
        ],
    );
    decide(
        ctx,
        `S3-doctor[${name}]`,
        "doctor is healthy on the clean rendered fixture",
        [
            { ok: doctor.exit === 0, name: "doctor exit 0", detail: `exit ${doctor.exit}` },
            { ok: /result: HEALTHY/.test(doctor.stdout + doctor.stderr), name: "result: HEALTHY" },
            { ok: /review-roster PASS/.test(doctor.stdout + doctor.stderr), name: "review-roster PASS", detail: oneLine(((doctor.stdout + doctor.stderr).match(/review-roster PASS[^\n]*/) || [""])[0], 160) },
        ],
    );
    return { fixture, home, harnessEnv, artifactPath, commits, fixtureHead, update, doctor, artifact };
}

// Negative-control tampers, applied AFTER the clean render + doctor.
function applyVariant(ctx, name, r) {
    const { fixture, artifactPath } = r;
    if (name === "n1") {
        const file = path.join(fixture, "opencode.jsonc");
        const text = fs.readFileSync(file, "utf8");
        const located = locateJsonObjectMember(text, SEAT.perf);
        fs.writeFileSync(file, text.slice(0, located.start) + text.slice(located.end));
        return `removed agent block "${SEAT.perf}" from opencode.jsonc (${located.text.length} chars; the orchestrator's task allow-rule is left in place)`;
    }
    if (name === "n2") {
        const original = fs.readFileSync(artifactPath, "utf8");
        const artifact = JSON.parse(original);
        const before = artifact.roster.seats.length;
        artifact.roster.seats = artifact.roster.seats.filter((s) => s.id !== SEAT.perf);
        const indent = /^{\n( +)"/.exec(original)?.[1].length ?? 2;
        fs.writeFileSync(artifactPath, JSON.stringify(artifact, null, indent) + (original.endsWith("\n") ? "\n" : ""));
        return `removed seat "${SEAT.perf}" from roster.seats (${before} -> ${artifact.roster.seats.length}); tiers.free.leaves and panel.leaf_roles unchanged (${artifact.tiers[0].leaves.join(",")}); active_count still ${artifact.roster.active_count}`;
    }
    throw new Error(`unknown variant ${name}`);
}

// ═══════════════════════════════════════════════════════════════════════════
// HOST: docker
// ═══════════════════════════════════════════════════════════════════════════

function doctorSummary(result) {
    const text = (result.stdout ?? "") + (result.stderr ?? "");
    const fails = [...text.matchAll(/^\s*([\w-]+)\s+FAIL\b/gm)].map((m) => m[1]);
    const rosterLine = oneLine((text.match(/review-roster (?:PASS|FAIL)[^\n]*/) || [""])[0], 400);
    const failLines = text.split("\n").filter((line) => /^\s*[\w-]+\s+FAIL\b/.test(line)).map((line) => oneLine(line, 320));
    return { exit: result.exit, healthy: /result: HEALTHY/.test(text), fails: [...new Set(fails)], rosterLine, failLines };
}

function dockerCollect(ctx, dir, scenario, barrierMs, timeoutMs) {
    const project = scenario === "smoke" ? "/work/smoke" : "/work/fixture";
    if (scenario === "smoke") {
        fs.rmSync(dir, { recursive: true, force: true });
        fs.mkdirSync(path.join(dir, "smoke"), { recursive: true });
        fs.writeFileSync(path.join(dir, "smoke", "README.md"), "# smoke\n");
        fs.mkdirSync(path.join(dir, "home"), { recursive: true });
    }
    const args = [
        "run",
        "--rm",
        "--network",
        "none",
        "--user",
        `${process.getuid()}:${process.getgid()}`,
        "-e",
        "HOME=/work/home",
        "-e",
        "OPENCODE_DISABLE_MODELS_FETCH=1",
        "-e",
        `MOCK_BARRIER_MS=${barrierMs}`,
        "-v",
        `${HERE}:/suite:ro`,
        "-v",
        `${dir}:/work:rw`,
        "-w",
        project,
        IMAGE_TAG,
        "node",
        "/suite/run-e2e.mjs",
        "collect",
        "--scenario",
        scenario,
    ];
    const r = run(ctx.steps, `S4-collect[${scenario}]`, "docker", args, { timeout: timeoutMs + 120000 });
    const out = path.join(dir, "out");
    return { result: r, out, collect: readJson(path.join(out, "collect.json")), dir };
}

// ═══════════════════════════════════════════════════════════════════════════
// CONTAINER: collect mode
// ═══════════════════════════════════════════════════════════════════════════

function stageDeps(dir, withPackage) {
    const deps = "/opt/canary-deps";
    const t0 = Date.now();
    fs.mkdirSync(dir, { recursive: true });
    fs.cpSync(path.join(deps, "node_modules"), path.join(dir, "node_modules"), { recursive: true });
    fs.copyFileSync(path.join(deps, "package-lock.json"), path.join(dir, "package-lock.json"));
    if (withPackage) fs.copyFileSync(path.join(deps, "package.json"), path.join(dir, "package.json"));
    return `${dir} (${Date.now() - t0}ms)`;
}

async function containerCollect(scenario) {
    const out = "/work/out";
    const home = "/work/home";
    const project = scenario === "smoke" ? "/work/smoke" : "/work/fixture";
    fs.rmSync(out, { recursive: true, force: true });
    fs.mkdirSync(out, { recursive: true });
    for (const sub of [".config", path.join(".local", "share"), path.join(".local", "state"), ".cache"]) fs.mkdirSync(path.join(home, sub), { recursive: true });

    // OpenCode (v1.19.6) runs a dependency install for every `.opencode` dir
    // and for the global config dir, and plugin init waits for it. With no
    // network that install never returns, so pre-satisfy its no-op check.
    const staged = [];
    if (scenario !== "smoke") {
        staged.push(stageDeps(path.join(project, ".opencode"), false));
        staged.push(stageDeps(path.join(home, ".config", "opencode"), true));
    }

    const barrierMs = Number(process.env.MOCK_BARRIER_MS) || 20000;
    const mock = await mockMod.startMock({ log: path.join(out, "mock-log.jsonl"), barrierTimeoutMs: barrierMs, turnDelayMs: 100 });
    // The CONFIG default is DEFAULT_MODEL. The session is started on
    // SESSION_MODEL (`--model` below), a different model on purpose.
    const content = JSON.stringify({
        $schema: "https://opencode.ai/config.json",
        model: `${PROVIDER}/${DEFAULT_MODEL}`,
        subagent_depth: 6,
        provider: {
            [PROVIDER]: {
                name: "Mock LLM",
                npm: "@ai-sdk/openai-compatible",
                options: { baseURL: `http://127.0.0.1:${mock.port}/v1`, apiKey: "dummy-key" },
                models: Object.fromEntries(
                    MODELS.map((id) => [id, { name: id, tool_call: true, attachment: false, reasoning: false, temperature: false, limit: { context: 200000, output: 8192 } }]),
                ),
            },
        },
    });
    const env = {
        ...process.env,
        HOME: home,
        XDG_CONFIG_HOME: path.join(home, ".config"),
        XDG_DATA_HOME: path.join(home, ".local", "share"),
        XDG_STATE_HOME: path.join(home, ".local", "state"),
        XDG_CACHE_HOME: path.join(home, ".cache"),
        OPENCODE_CONFIG_CONTENT: content,
        OPENCODE_DISABLE_MODELS_FETCH: "1",
        OPENCODE_LOG_LEVEL: "warn",
    };

    function opencode(args, name, timeoutMs) {
        const t0 = Date.now();
        return new Promise((resolve) => {
            const child = spawn("opencode", args, { cwd: project, env, stdio: ["ignore", "pipe", "pipe"] });
            let stdout = "";
            let stderr = "";
            let timedOut = false;
            child.stdout.on("data", (d) => (stdout += d));
            child.stderr.on("data", (d) => (stderr += d));
            const timer = setTimeout(() => {
                timedOut = true;
                child.kill("SIGKILL");
            }, timeoutMs);
            child.on("close", (code) => {
                clearTimeout(timer);
                fs.writeFileSync(path.join(out, `${name}.stdout`), stdout);
                fs.writeFileSync(path.join(out, `${name}.stderr`), stderr);
                resolve({ code, timedOut, ms: Date.now() - t0, stdout, stderr, args });
            });
        });
    }

    const version = spawnSync("opencode", ["--version"], { encoding: "utf8", env });
    const runTimeoutMs = scenario === "main" ? barrierMs + 90000 : barrierMs + 60000;
    // `--model` (v1.19.6: "-m, --model  model to use in the format of
    // provider/model") starts the ROOT session on SESSION_MODEL. Every agent
    // that carries no `model` key is then observed on the wire: the session's
    // model (inheritance) or DEFAULT_MODEL (default fallback).
    const run =
        scenario === "smoke"
            ? await opencode(["run", "--format", "json", "--title", "canary-smoke", "--model", `${PROVIDER}/${SESSION_MODEL}`, "Say hi in three words."], "run", runTimeoutMs)
            : await opencode(
                  ["run", "--format", "json", "--title", `canary-${scenario}`, "--model", `${PROVIDER}/${SESSION_MODEL}`, "--command", "commit-review", REVIEW_ARGS],
                  "run",
                  runTimeoutMs,
              );
    const lines = run.stdout.split("\n").filter(Boolean).map((line) => {
        try {
            return JSON.parse(line);
        } catch {
            return { type: "non-json", line };
        }
    });
    fs.writeFileSync(path.join(out, "stream.json"), JSON.stringify(lines, null, 2));

    const sessions = { root: null, orchestrator: null, leaves: [] };
    const rootId = lines.find((l) => l.sessionID)?.sessionID;
    const rootTask = lines.find((l) => l.type === "tool_use" && l.part && l.part.tool === "task");
    const exports = {};
    async function exportSession(id, name) {
        if (!id) return null;
        const r = await opencode(["export", id], name, 60000);
        fs.writeFileSync(path.join(out, `${name}.json`), r.stdout);
        try {
            return JSON.parse(r.stdout);
        } catch {
            return null;
        }
    }
    if (rootId) {
        sessions.root = rootId;
        exports.root = await exportSession(rootId, "export-root");
        const orchId = rootTask?.part?.state?.metadata?.sessionId;
        if (orchId) {
            sessions.orchestrator = orchId;
            exports.orchestrator = await exportSession(orchId, "export-orchestrator");
            const parts = (exports.orchestrator?.messages ?? []).flatMap((m) => m.parts ?? []);
            for (const part of parts.filter((p) => p.type === "tool" && p.tool === "task")) {
                const seat = part.state?.input?.subagent_type;
                const leafId = part.state?.metadata?.sessionId;
                if (!leafId || !seat) continue;
                sessions.leaves.push({ seat, id: leafId });
                await exportSession(leafId, `export-leaf-${seat}`);
            }
        }
    }
    await mock.close();

    const autoReject = run.stderr.split("\n").filter((l) => /auto-rejecting/.test(l));
    const summary = {
        scenario,
        label: LABEL,
        opencode_version: (version.stdout ?? "").trim(),
        // The two models that make O2's inheritance check discriminating.
        default_model: `${PROVIDER}/${DEFAULT_MODEL}`,
        session_model: `${PROVIDER}/${SESSION_MODEL}`,
        run: {
            args: run.args,
            exit: run.code,
            timed_out: run.timedOut,
            ms: run.ms,
            stdout_bytes: run.stdout.length,
            stderr_bytes: run.stderr.length,
            line_types: lines.map((l) => l.type),
            non_json_lines: lines.filter((l) => l.type === "non-json").map((l) => l.line),
            error_lines: lines.filter((l) => l.type === "error"),
            auto_reject_lines: autoReject,
            stderr_tail: run.stderr.split("\n").slice(-12).join("\n"),
        },
        sessions,
        deps_staged: staged,
        config_content: JSON.parse(content),
    };
    fs.writeFileSync(path.join(out, "collect.json"), JSON.stringify(summary, null, 2));
    process.stdout.write(
        `[collect:${scenario}] opencode ${summary.opencode_version}; run exit ${run.code} in ${(run.ms / 1000).toFixed(1)}s; ` +
            `lines=${[...new Set(lines.map((l) => l.type))].join(",")}; root=${sessions.root} orchestrator=${sessions.orchestrator} leaves=${sessions.leaves.length}; auto-reject lines=${autoReject.length}\n`,
    );
    process.exit(run.timedOut ? 3 : 0);
}

// ═══════════════════════════════════════════════════════════════════════════
// HOST: evidence readers + assertions
// ═══════════════════════════════════════════════════════════════════════════

function loadEvidence(out, seats) {
    const stream = readJson(path.join(out, "stream.json")) ?? [];
    const mock = readJsonl(path.join(out, "mock-log.jsonl"));
    const requests = mock.filter((r) => r.ev === "request");
    const responses = mock.filter((r) => r.ev === "response");
    const barrier = mock.filter((r) => r.ev === "barrier");
    const rootExport = readJson(path.join(out, "export-root.json"));
    const orchExport = readJson(path.join(out, "export-orchestrator.json"));
    const leafExports = Object.fromEntries(seats.map((seat) => [seat, readJson(path.join(out, `export-leaf-${seat}.json`))]));
    const rootTaskLine = stream.find((l) => l.type === "tool_use" && l.part && l.part.tool === "task");
    const rootTaskPart = rootTaskLine?.part ?? null;
    const orchParts = (orchExport?.messages ?? []).flatMap((m) => m.parts ?? []);
    const orchTasks = orchParts.filter((p) => p.type === "tool" && p.tool === "task");
    const taskBySeat = Object.fromEntries(orchTasks.map((p) => [p.state?.input?.subagent_type, p]));
    const aggregate = rootTaskPart?.state?.output ? extractJson(rootTaskPart.state.output) : null;
    // Export shape (v1.19.6): messages[].info.{role, agent, modelID, providerID}
    // and messages[].parts[]; session info.model.{id (bare), providerID}.
    const assistantMsgs = (exp) => (exp?.messages ?? []).filter((m) => m.info?.role === "assistant");
    const finalText = (exp) => {
        const texts = assistantMsgs(exp).flatMap((m) => (m.parts ?? []).filter((p) => p.type === "text").map((p) => p.text));
        return texts.length ? texts[texts.length - 1] : "";
    };
    const dispatch = responses.flatMap((r) => r.dispatch ?? []);
    const tokenFor = (seat) => dispatch.find((d) => d.subagent_type === seat)?.token ?? null;
    const leafRequests = (seat) => requests.filter((r) => r.klass === "leaf" && r.seat === seat);
    return { stream, mock, requests, responses, barrier, rootExport, orchExport, leafExports, rootTaskPart, orchParts, orchTasks, taskBySeat, aggregate, assistantMsgs, finalText, dispatch, tokenFor, leafRequests };
}

function modelLine(ev, seat) {
    const reqs = ev.leafRequests(seat);
    const models = [...new Set(reqs.map((r) => r.model))];
    return `${reqs.length} request(s), model(s) on the wire: ${models.join(",") || "(none)"}`;
}

// ── O5 helpers: one prompt body for every seat ──
// Whole-prompt byte equality is impossible by this suite's own design: O2
// runs every seat on a DIFFERENT model, and OpenCode names the model in the
// first line of its environment block (v1.19.6 session/system.ts:
// `You are powered by the model named ${model.api.id}. The exact model ID is
// ${model.providerID}/${model.api.id}`). That ONE line is the ONLY text O5
// normalizes: it is matched as a whole line, it must carry the request's own
// wire model, and it must occur exactly once. Nothing else is touched — no
// whitespace is trimmed, no other line is rewritten — and everything else
// must be byte-identical.
const MODEL_LINE_PLACEHOLDER = "<the runtime's model-identification line, normalized by O5>";
function normalizeModelLine(system, model) {
    const line = `You are powered by the model named ${model}. The exact model ID is ${PROVIDER}/${model}`;
    const re = new RegExp(`^${line.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}$`, "gm");
    const occurrences = (system.match(re) ?? []).length;
    return { text: system.replace(re, MODEL_LINE_PLACEHOLDER), occurrences };
}

function sha256hex(text) {
    return "sha256:" + crypto.createHash("sha256").update(text, "utf8").digest("hex");
}

// The first differing line of two texts, for the evidence when equality fails.
function firstDiffLine(a, b) {
    const la = a.split("\n");
    const lb = b.split("\n");
    const i = la.findIndex((line, n) => line !== lb[n]);
    if (i < 0) return la.length === lb.length ? "identical" : `line count ${la.length} vs ${lb.length}`;
    return `line ${i + 1}: ${JSON.stringify(trim(la[i], 80))} vs ${JSON.stringify(trim(lb[i], 80))}`;
}

// Shared sub-assertion: EVERY scenario (smoke, main, n1, n2) asserts that no
// permission ask was auto-rejected in its `opencode run` (a missing collect
// record cannot pass it).
function noAutoReject(col) {
    const n = col.collect?.run?.auto_reject_lines?.length;
    return { ok: col.collect !== null && n === 0, name: "no permission ask was auto-rejected", detail: `${n ?? "?"} auto-rejecting line(s)` };
}

function assertSmoke(ctx, col) {
    const ev = loadEvidence(col.out, []);
    const textLines = ev.stream.filter((l) => l.type === "text");
    const sawSession = ev.requests.length > 0 && ev.requests.some((r) => r.model === SESSION_MODEL);
    decide(
        ctx,
        "S2c-runtime-smoke",
        "the pinned runtime accepts the mock provider config (one-turn `opencode run` completes)",
        [
            { ok: col.collect !== null, name: "collect.json written" },
            { ok: col.result.exit === 0, name: "container exit 0", detail: `exit ${col.result.exit}` },
            { ok: col.collect?.run?.exit === 0 && !col.collect?.run?.timed_out, name: "opencode run exit 0", detail: col.collect ? `exit ${col.collect.run.exit}, ${col.collect.run.ms}ms` : "" },
            { ok: col.collect?.opencode_version === OPENCODE_VERSION, name: `opencode --version = ${OPENCODE_VERSION}`, detail: col.collect?.opencode_version ?? "" },
            { ok: textLines.length > 0, name: "a text part was streamed", detail: oneLine(textLines[0]?.part?.text, 120) },
            { ok: sawSession, name: `the mock saw ≥1 request on model=${SESSION_MODEL} (the \`--model\` value; the configured default is ${DEFAULT_MODEL})`, detail: `models on the wire: ${[...new Set(ev.requests.map((q) => q.model))].join(",") || "(none)"}; ${ev.requests.length} request(s)` },
            noAutoReject(col),
        ],
    );
}

// The O5 comparison — one prompt body for every seat — as the sub-checks of
// one decide(). Shared with O7, which re-runs it on the re-declared retention
// fixture: the mock kept every request's full system prompt
// (system/<seq>.txt); declared seats (config-block agents) and the shipped
// seat (a file-loaded agent) must receive the SAME text, and the one
// permitted difference is the runtime's model-identification line (see
// normalizeModelLine), because O2 runs the seats on different models.
function promptParitySubs(col, r, ev, seats) {
    const genPath = path.join(r.fixture, LEAF_PROMPT_REL);
    const leafBody = fs.existsSync(genPath) ? fs.readFileSync(genPath, "utf8").trim() : null;
    const kept = (q) => {
        const file = path.join(col.out, "system", `${q.seq}.txt`);
        return fs.existsSync(file) ? fs.readFileSync(file, "utf8") : null;
    };
    const leafReqs = seats.flatMap((seat) => ev.leafRequests(seat).map((q) => ({ seat, q })));
    const normalized = leafReqs.map(({ seat, q }) => {
        const text = kept(q);
        if (text === null) return { seat, q, missing: true };
        const n = normalizeModelLine(text, q.model);
        return { seat, q, text, intact: sha256hex(text) === q.system_sha256, ...n, hash: sha256hex(n.text), head: !!leafBody && text.startsWith(leafBody) };
    });
    const normHashes = (seat) => [...new Set(normalized.filter((n) => n.seat === seat && !n.missing).map((n) => n.hash))].sort();
    const sameAsShipped = (seat) => {
        const a = normHashes(seat);
        const b = normHashes(SEAT.fallback);
        return a.length > 0 && JSON.stringify(a) === JSON.stringify(b);
    };
    const diffAgainstShipped = (seat) => {
        const mine = normalized.find((n) => n.seat === seat && !n.missing);
        const ref = normalized.find((n) => n.seat === SEAT.fallback && !n.missing);
        return mine && ref ? firstDiffLine(mine.text, ref.text) : "no request to compare";
    };
    const allHashes = [...new Set(normalized.filter((n) => !n.missing).map((n) => n.hash))];
    return [
        {
            ok: leafReqs.length > 0 && normalized.every((n) => !n.missing),
            name: "every leaf request's full system prompt was kept by the mock (system/<seq>.txt)",
            detail: `${normalized.filter((n) => !n.missing).length}/${leafReqs.length} kept`,
        },
        {
            ok: normalized.every((n) => !n.missing && n.intact),
            name: "each kept system prompt hashes to the sha256 the mock logged for that request",
            detail: `${normalized.filter((n) => n.intact).length}/${leafReqs.length} intact`,
        },
        {
            ok: normalized.every((n) => !n.missing && n.occurrences === 1),
            name: "exactly ONE model-identification line per system prompt — the only text normalized (no trimming, no whitespace rewritten)",
            detail: normalized.map((n) => `#${n.q.seq}:${n.q.model}:${n.missing ? "missing" : n.occurrences}`).join(" "),
        },
        ...[SEAT.sec, SEAT.perf].map((seat) => ({
            ok: sameAsShipped(seat),
            name: `${seat}: every request's system prompt equals ${SEAT.fallback}'s byte for byte once that one line is replaced (${ev.leafRequests(seat).length} vs ${ev.leafRequests(SEAT.fallback).length} requests)`,
            detail: sameAsShipped(seat)
                ? `normalized sha256 ${normHashes(seat)[0]} on both sides`
                : `normalized ${seat}=${normHashes(seat).join(",") || "(none)"} ${SEAT.fallback}=${normHashes(SEAT.fallback).join(",") || "(none)"}; first difference between the raw prompts: ${diffAgainstShipped(seat)}`,
        })),
        {
            ok: allHashes.length === 1 && leafReqs.length > 0,
            name: `all ${leafReqs.length} leaf requests (every seat, every turn) reduce to ONE system prompt`,
            detail: allHashes.join(",") || "(none)",
        },
        ...seats.map((seat) => ({
            ok: !!leafBody && normalized.filter((n) => n.seat === seat).every((n) => !n.missing && n.head),
            name: `${seat}: the system prompt opens with the generated body-only leaf prompt (${leafBody?.length ?? 0} chars)`,
            detail: normalized.filter((n) => n.seat === seat).map((n) => `#${n.q.seq}:${n.missing ? "missing" : n.head}`).join(" "),
        })),
    ];
}

// One path's origin-hash record (`.vh-agent-harness/origin-hashes.json`), or
// null when the file or the entry is absent. The record is the harness's
// proof that it wrote the file; a retained copy must keep it.
function readOriginEntry(root, rel) {
    const file = path.join(root, ".vh-agent-harness", "origin-hashes.json");
    if (!fs.existsSync(file)) return null;
    try {
        return JSON.parse(fs.readFileSync(file, "utf8")).origin_hashes?.[rel] ?? null;
    } catch {
        return null;
    }
}

// The number of agent blocks whose `prompt` references the generated leaf
// prompt — the declared seats' registration in opencode.jsonc.
function declaredLeafPromptRefs(text) {
    return [...text.matchAll(/"prompt"\s*:\s*"\{file:\.opencode\/config\/commit-reviewer-leaf-prompt\.md\}"/g)].length;
}

// ── O6 / O7: the retained body-only leaf prompt ──
// A copy the harness generated is never removed automatically. O6: with no
// declared seat the file is kept exactly as it is — the live update is
// quiet, the dry-run says once that the file is retained, its origin-hash
// record is carried forward, doctor stays HEALTHY and diff reports nothing.
// O7: a dormant copy is not refreshed (a sentinel survives a dormant
// update), and re-declaring the seats refreshes it from the live leaf prompt
// — never a foreign-file refusal — after which every seat receives the same
// system prompt again (the O5 comparison, re-run on the re-declared fixture
// in a second container run).
function assertRetention(ctx, dir, r, barrierMs) {
    const { fixture, harnessEnv } = r;
    const genPath = path.join(fixture, LEAF_PROMPT_REL);
    const declPath = path.join(fixture, ".opencode", "repo-configs", "review-roster.json");
    const harness = (label, args, cwd = REPO) => run(ctx.steps, label, HARNESS, args, { cwd, env: harnessEnv });
    const jsoncText = () => fs.readFileSync(path.join(fixture, "opencode.jsonc"), "utf8");
    const declaredMembers = () => {
        try {
            locateJsonObjectMember(jsoncText(), SEAT.sec);
            locateJsonObjectMember(jsoncText(), SEAT.perf);
            return true;
        } catch {
            return false;
        }
    };

    // ── O6: undeclare, then the dormant life ──
    const declaredBefore = fs.readFileSync(genPath, "utf8");
    const originBefore = readOriginEntry(fixture, LEAF_PROMPT_REL);
    fs.rmSync(declPath);
    const dry = harness("S5-retention-dry-run", ["update", "--dry-run", "--target", fixture]);
    const dormant = harness("S5-retention-update", ["update", "--target", fixture]);
    const doctor = harness("S5-retention-doctor", ["doctor", "--target", fixture]);
    const dsum = doctorSummary(doctor);
    const doctorText = doctor.stdout + doctor.stderr;
    const diff = harness("S5-retention-diff", ["diff"], fixture);
    const dormantText = dormant.stdout + dormant.stderr;
    const diffText = diff.stdout + diff.stderr;
    const kept = fs.existsSync(genPath) && fs.readFileSync(genPath, "utf8") === declaredBefore;
    const originAfter = readOriginEntry(fixture, LEAF_PROMPT_REL);
    const notices = dry.stderr.match(/seam: notice: [^\n]*/g) ?? [];
    const retainedLine = (doctorText.match(/retained: [^\n]*/) || [""])[0];
    decide(
        ctx,
        "O6",
        "with no declared seat the generated leaf prompt is retained as it is — never removed, quiet, with doctor HEALTHY and diff clean — and the dry-run says so once",
        [
            { ok: dry.exit === 0, name: "update --dry-run exit 0", detail: `exit ${dry.exit} — ${oneLine(firstMeaningful(dry), 120)}` },
            { ok: notices.length === 1 && notices[0].includes(`${LEAF_PROMPT_REL} is a retained body-only leaf prompt`), name: "update --dry-run prints exactly ONE retention notice", detail: oneLine(notices[0] ?? "(none)", 240) },
            { ok: fs.readFileSync(genPath, "utf8") === declaredBefore, name: "the dry-run wrote nothing (the file is as it was)" },
            { ok: dormant.exit === 0, name: "update exit 0", detail: `exit ${dormant.exit} — ${oneLine((dormant.stdout.match(/review roster:[^\n]*/) || [""])[0], 160)}` },
            {
                ok: !dormantText.includes(LEAF_PROMPT_REL) && !/seam: (?:notice|warning):[^\n]*leaf prompt/.test(dormantText),
                name: "the live dormant update is quiet about the retained copy (no path, no notice, no warning)",
                detail: oneLine((dormantText.match(/seam: (?:notice|warning):[^\n]*/) || ["(no seam notice/warning line)"])[0], 160),
            },
            { ok: kept, name: "the file is kept byte for byte", detail: kept ? `${declaredBefore.length} chars` : "changed or gone" },
            { ok: !!originBefore && originAfter === originBefore, name: "its origin-hash record is carried forward", detail: `before=${originBefore ?? "(none)"} after=${originAfter ?? "(none)"}` },
            { ok: declaredLeafPromptRefs(jsoncText()) === 0 && !declaredMembers(), name: "no declared block remains (no agent references the leaf prompt)", detail: `${declaredLeafPromptRefs(jsoncText())} reference(s); declared members present=${declaredMembers()}` },
            { ok: doctor.exit === 0 && dsum.healthy, name: "doctor is HEALTHY", detail: `exit ${doctor.exit}${dsum.fails.length ? `, FAIL: ${dsum.fails.join(", ")}` : ""}` },
            { ok: /review-roster PASS/.test(doctorText), name: "review-roster PASS", detail: dsum.rosterLine },
            { ok: retainedLine.includes(`retained: ${LEAF_PROMPT_REL}`), name: "doctor's review-roster section carries the one informational retained line", detail: oneLine(retainedLine || "(none)", 240) },
            { ok: diff.exit === 0 && /\b0 unexpected\b/.test(diffText) && !diffText.includes(LEAF_PROMPT_REL), name: "diff reports nothing unexpected and nothing about the retained copy", detail: `exit ${diff.exit}; ${oneLine((diffText.match(/summary:[^\n]*/) || [""])[0], 160)}` },
        ],
    );

    // ── O7: a sentinel survives a dormant update; re-declaring refreshes ──
    const sentinel = "# SENTINEL — written over the retained copy while dormant; not the leaf prompt.\n";
    fs.writeFileSync(genPath, sentinel);
    const beside = harness("S5-retention-sentinel-update", ["update", "--target", fixture]);
    const sentinelKept = fs.existsSync(genPath) && fs.readFileSync(genPath, "utf8") === sentinel;
    const originKept = readOriginEntry(fixture, LEAF_PROMPT_REL) === originBefore;
    fs.writeFileSync(declPath, JSON.stringify(DECLARATION, null, 4) + "\n");
    const redeclared = harness("S5-retention-redeclare-update", ["update", "--target", fixture]);
    const tail = leafPromptTail(fixture);
    const refreshed = fs.existsSync(genPath) && fs.readFileSync(genPath, "utf8") === declaredBefore;
    const refs = declaredLeafPromptRefs(jsoncText());
    const besideText = beside.stdout + beside.stderr;
    const redeclaredText = redeclared.stdout + redeclared.stderr;
    // The parity half needs the runtime: a second container run, on the
    // re-declared fixture (the declared seats are registered again).
    const col = dockerCollect(ctx, dir, "retention", Math.min(barrierMs, 3000), 180000);
    const ev = loadEvidence(col.out, [SEAT.fallback, SEAT.sec, SEAT.perf]);
    decide(
        ctx,
        "O7",
        "a dormant copy is not refreshed; re-declaring a seat refreshes it from the live leaf prompt without a foreign-file refusal, and every seat receives the same system prompt again",
        [
            { ok: beside.exit === 0 && !besideText.includes(LEAF_PROMPT_REL), name: "the dormant update beside the sentinel succeeds and is quiet", detail: `exit ${beside.exit}` },
            { ok: sentinelKept, name: "a dormant update leaves the sentinel untouched (no refresh while dormant)", detail: sentinelKept ? `${sentinel.length} chars kept` : "changed or gone" },
            { ok: originKept, name: "the origin-hash record is still carried", detail: `record=${originKept ? "carried" : "changed or gone"}` },
            { ok: redeclared.exit === 0 && !redeclaredText.includes("not generated by the harness"), name: "re-declaring the seats refreshes the copy — never a foreign-file refusal", detail: `exit ${redeclared.exit}; ${oneLine((redeclared.stdout.match(/review roster:[^\n]*/) || [""])[0], 160)}` },
            { ok: refreshed && tail.ok, name: "the file is the rendered leaf prompt's body again", detail: tail.detail },
            { ok: refs === 2, name: "both declared seats reference the leaf prompt again", detail: `${refs} reference(s)` },
            { ok: col.result.exit === 0 && col.collect?.run?.exit === 0, name: "the second container run completed", detail: `container exit ${col.result.exit}, opencode exit ${col.collect?.run?.exit}` },
            noAutoReject(col),
            ...promptParitySubs(col, r, ev, [SEAT.fallback, SEAT.sec, SEAT.perf]),
        ],
    );
}

function assertMain(ctx, col, r) {
    const ev = loadEvidence(col.out, [SEAT.fallback, SEAT.sec, SEAT.perf]);
    const { taskBySeat, aggregate, rootTaskPart } = ev;
    const seats = [SEAT.fallback, SEAT.sec, SEAT.perf];

    // ── O1 dispatch by full ID ──
    const leafIds = seats.map((seat) => taskBySeat[seat]?.state?.metadata?.sessionId ?? null);
    decide(
        ctx,
        "O1",
        "declared seats are dispatched by FULL agent ID with distinct sessions",
        [
            { ok: col.result.exit === 0 && col.collect?.run?.exit === 0, name: "run completed", detail: `container exit ${col.result.exit}, opencode exit ${col.collect?.run?.exit}` },
            noAutoReject(col),
            {
                ok: rootTaskPart?.state?.input?.subagent_type === ORCHESTRATOR && rootTaskPart?.state?.status === "completed",
                name: `root task part -> ${ORCHESTRATOR} completed (JSON stream)`,
                detail: `subagent_type=${rootTaskPart?.state?.input?.subagent_type} status=${rootTaskPart?.state?.status}`,
            },
            {
                ok: !!ev.orchExport && ev.orchExport.info?.id === rootTaskPart?.state?.metadata?.sessionId && ev.orchExport.info?.agent === ORCHESTRATOR && ev.orchExport.info?.parentID === col.collect?.sessions?.root,
                name: "orchestrator export is the root task's child session",
                detail: `orchestrator=${ev.orchExport?.info?.id} parent=${ev.orchExport?.info?.parentID} agent=${ev.orchExport?.info?.agent}`,
            },
            ...[SEAT.sec, SEAT.perf].map((seat) => ({
                ok: taskBySeat[seat]?.state?.status === "completed",
                name: `task part for ${seat} completed`,
                detail: taskBySeat[seat] ? `status=${taskBySeat[seat].state.status} sessionId=${taskBySeat[seat].state.metadata?.sessionId} model=${taskBySeat[seat].state.metadata?.model?.modelID}` : "no task part for this seat",
            })),
            {
                ok: new Set(leafIds).size === seats.length && leafIds.every(Boolean),
                name: "the three leaf sessions have distinct session ids",
                detail: leafIds.join(" | "),
            },
            ...seats.map((seat) => ({
                ok: !!ev.leafExports[seat] && ev.leafExports[seat].info?.id === taskBySeat[seat]?.state?.metadata?.sessionId && ev.leafExports[seat].info?.agent === seat && ev.leafExports[seat].info?.parentID === ev.orchExport?.info?.id,
                name: `leaf export for ${seat}: agent=${seat}, parent=orchestrator`,
                detail: ev.leafExports[seat] ? `id=${ev.leafExports[seat].info?.id} agent=${ev.leafExports[seat].info?.agent}` : "no leaf export",
            })),
            { ok: seats.every((seat) => ev.leafRequests(seat).length >= 2), name: "every seat made ≥2 model requests (tool turn + verdict)", detail: seats.map((seat) => `${seat}:${ev.leafRequests(seat).length}`).join(" ") },
        ],
    );

    // ── O2 model per seat ──
    // Two behaviors produce the same wire model when the session runs on the
    // configured default: (A) a seat with no `model` key inherits the calling
    // session's model — the product claim; (B) it falls back to the configured
    // default. The root session is started on SESSION_MODEL while the config
    // default is DEFAULT_MODEL, so under B the fallback seat's requests would
    // carry DEFAULT_MODEL and the named check below FAILS.
    const rootMsgs = ev.assistantMsgs(ev.rootExport);
    const rootModel = ev.rootExport?.info?.model;
    const runArgs = col.collect?.run?.args ?? [];
    const modelFlag = runArgs[runArgs.indexOf("--model") + 1];
    const fallbackReqs = ev.leafRequests(SEAT.fallback);
    const fallbackModels = [...new Set(fallbackReqs.map((q) => q.model))];
    const onDefault = fallbackReqs.filter((q) => q.model === DEFAULT_MODEL).length;
    const fallbackMeta = taskBySeat[SEAT.fallback]?.state?.metadata?.model;
    const fallbackExp = ev.leafExports[SEAT.fallback];
    const fallbackMsgs = ev.assistantMsgs(fallbackExp);
    const orchWire = [...new Set(ev.requests.filter((q) => q.klass === "orchestrator").map((q) => q.model))];
    decide(
        ctx,
        "O2",
        `each seat runs on its bound model; the unresolved seat inherits the calling SESSION's model (${SESSION_MODEL}), not the configured default (${DEFAULT_MODEL})`,
        [
            {
                // Precondition, so the inheritance check cannot pass vacuously:
                // the two models differ AND `--model` took effect on the root
                // session (its export and every root assistant message).
                ok: DEFAULT_MODEL !== SESSION_MODEL
                    && modelFlag === `${PROVIDER}/${SESSION_MODEL}`
                    && rootModel?.id === SESSION_MODEL
                    && rootModel?.providerID === PROVIDER
                    && rootMsgs.length > 0
                    && rootMsgs.every((m) => m.info.modelID === SESSION_MODEL && m.info.providerID === PROVIDER),
                name: `the root session ran on ${PROVIDER}/${SESSION_MODEL} (--model), not on the configured default ${PROVIDER}/${DEFAULT_MODEL}: the fixture can separate inheritance from default fallback`,
                detail: `config default=${col.collect?.config_content?.model ?? "?"} run --model=${modelFlag ?? "?"} root info.model=${rootModel?.providerID}/${rootModel?.id} root assistant modelIDs=${[...new Set(rootMsgs.map((m) => `${m.info.providerID}/${m.info.modelID}`))].join(",") || "(none)"}`,
            },
            ...seats.map((seat) => {
                const expected = SEAT_MODEL[seat];
                const models = [...new Set(ev.leafRequests(seat).map((q) => q.model))];
                return { ok: models.length === 1 && models[0] === expected, name: `${seat}: wire model = ${expected}`, detail: modelLine(ev, seat) };
            }),
            ...seats.map((seat) => {
                const expected = SEAT_MODEL[seat];
                const meta = taskBySeat[seat]?.state?.metadata?.model;
                return { ok: meta?.modelID === expected && meta?.providerID === PROVIDER, name: `${seat}: task metadata.model = ${PROVIDER}/${expected}`, detail: meta ? `${meta.providerID}/${meta.modelID}` : "no metadata" };
            }),
            ...seats.map((seat) => {
                const expected = SEAT_MODEL[seat];
                const exp = ev.leafExports[seat];
                const msgs = ev.assistantMsgs(exp);
                return {
                    ok: exp?.info?.model?.id === expected && exp?.info?.model?.providerID === PROVIDER && msgs.length > 0 && msgs.every((m) => m.info.modelID === expected && m.info.providerID === PROVIDER && m.info.agent === seat),
                    name: `${seat}: session model ${PROVIDER}/${expected}; all ${msgs.length} assistant messages modelID=${expected}, agent=${seat}`,
                    detail: exp ? `info.model=${exp.info?.model?.providerID}/${exp.info?.model?.id} ${[...new Set(msgs.map((m) => `${m.info.providerID}/${m.info.modelID}`))].join(",")}` : "no export",
                };
            }),
            {
                // The A-vs-B check for the fallback seat, cross-checked on all
                // four surfaces (wire, task metadata, child session info.model,
                // the child's assistant messages). Under B the wire model is
                // DEFAULT_MODEL and this line is FAIL.
                ok: fallbackReqs.length > 0
                    && fallbackModels.length === 1
                    && fallbackModels[0] === SESSION_MODEL
                    && fallbackMeta?.modelID === SESSION_MODEL
                    && fallbackMeta?.providerID === PROVIDER
                    && fallbackExp?.info?.model?.id === SESSION_MODEL
                    && fallbackExp?.info?.model?.providerID === PROVIDER
                    && fallbackMsgs.length > 0
                    && fallbackMsgs.every((m) => m.info.modelID === SESSION_MODEL && m.info.providerID === PROVIDER),
                name: `${SEAT.fallback} (no model key) ran on the SESSION model ${SESSION_MODEL} and NOT on the configured default ${DEFAULT_MODEL}: session-model fallback, not default fallback`,
                detail: `wire=${fallbackModels.join(",") || "(none)"} (${fallbackReqs.length} request(s), ${onDefault} on ${DEFAULT_MODEL}); metadata.model=${fallbackMeta?.providerID}/${fallbackMeta?.modelID}; child info.model=${fallbackExp?.info?.model?.providerID}/${fallbackExp?.info?.model?.id}; assistant modelIDs=${[...new Set(fallbackMsgs.map((m) => `${m.info.providerID}/${m.info.modelID}`))].join(",") || "(none)"}`,
            },
            {
                // The fallback seat's CALLING session is the orchestrator, which
                // carries no `model` key either: the inheritance must hold on
                // this hop as well, or the seat would inherit the default one
                // level up (which the check above would then report as FAIL).
                ok: orchWire.length === 1
                    && orchWire[0] === SESSION_MODEL
                    && rootTaskPart?.state?.metadata?.model?.modelID === SESSION_MODEL
                    && rootTaskPart?.state?.metadata?.model?.providerID === PROVIDER,
                name: `the orchestrator itself (no model key) inherits the session model ${SESSION_MODEL} — it is the fallback seat's calling session`,
                detail: `wire=${orchWire.join(",") || "(none)"} metadata=${rootTaskPart?.state?.metadata?.model?.providerID}/${rootTaskPart?.state?.metadata?.model?.modelID}`,
            },
            {
                ok: taskBySeat[SEAT.sec]?.state?.metadata?.model?.modelID !== taskBySeat[SEAT.perf]?.state?.metadata?.model?.modelID && taskBySeat[SEAT.sec]?.state?.metadata?.model?.modelID === SEAT_MODEL[SEAT.sec],
                name: "the two same-suffix seats run on two DISTINCT models (no selector cross-wiring)",
                detail: `sec=${taskBySeat[SEAT.sec]?.state?.metadata?.model?.modelID} perf=${taskBySeat[SEAT.perf]?.state?.metadata?.model?.modelID}`,
            },
        ],
    );

    // ── O3 prompt delivery and attribution ──
    const tokens = Object.fromEntries(seats.map((seat) => [seat, ev.tokenFor(seat)]));
    const tokensSeen = seats.map((seat) => [...new Set(ev.leafRequests(seat).map((q) => q.leaf_token))]);
    decide(
        ctx,
        "O3",
        "the seat prompt is delivered and every result is attributed without collision",
        [
            ...seats.map((seat) => {
                const reqs = ev.leafRequests(seat);
                return {
                    ok: reqs.length > 0 && reqs.every((q) => q.markers?.leaf_prompt === true && q.markers?.leaf_body === true),
                    name: `${seat}: every request's system prompt carries the leaf prompt markers`,
                    detail: reqs.map((q) => `#${q.seq}:prompt=${q.markers?.leaf_prompt},body=${q.markers?.leaf_body}`).join(" "),
                };
            }),
            ...seats.map((seat) => {
                // A `{file:}` prompt reference is substituted with the RAW
                // file. A seat whose system prompt opens with `---` is getting
                // the agent file's YAML frontmatter as part of its prompt.
                const reqs = ev.leafRequests(seat);
                return {
                    ok: reqs.length > 0 && reqs.every((q) => q.system_starts_with_frontmatter === false),
                    name: `${seat}: no request's system prompt opens with raw YAML frontmatter`,
                    detail: reqs.map((q) => `#${q.seq}:frontmatter=${q.system_starts_with_frontmatter}`).join(" "),
                };
            }),
            ...seats.map((seat) => ({
                ok: !!tokens[seat] && tokensSeen[seats.indexOf(seat)].length === 1 && tokensSeen[seats.indexOf(seat)][0] === tokens[seat],
                name: `${seat}: every request carries the dispatched token ${tokens[seat]}`,
                detail: `dispatched=${tokens[seat]} seen=${tokensSeen[seats.indexOf(seat)].join(",")}`,
            })),
            ...seats.map((seat) => {
                const lastReq = ev.leafRequests(seat).at(-1);
                const text = ev.finalText(ev.leafExports[seat]);
                const expected = `REVIEW-SEAT:${seat} REVIEW-TOKEN:${tokens[seat]} REQTOKEN:${lastReq?.reqtok}`;
                return { ok: text.includes(expected), name: `${seat}: its session's final text echoes its own seat, token and request token`, detail: `expected "${expected}" ${text.includes(expected) ? "present" : "ABSENT"}` };
            }),
            {
                ok: !!tokens[SEAT.sec] && !!tokens[SEAT.perf] && !!tokens[SEAT.fallback]
                    && tokens[SEAT.sec] !== tokens[SEAT.perf]
                    && tokens[SEAT.fallback] !== tokens[SEAT.sec]
                    && tokens[SEAT.fallback] !== tokens[SEAT.perf],
                name: "the three leaf tokens are pairwise distinct (sec≠perf, fallback≠sec, fallback≠perf)",
                detail: seats.map((seat) => `${seat}=${tokens[seat]}`).join(" "),
            },
            ...seats.map((seat) => {
                const entry = aggregate?.leaf_results?.[`tier1_${seat}`];
                return { ok: entry?.seat_echo === seat && entry?.token === tokens[seat], name: `aggregate leaf_results.tier1_${seat} echoes the right seat + token`, detail: entry ? `seat_echo=${entry.seat_echo} token=${entry.token}` : "missing" };
            }),
            {
                // Non-empty guard: an empty task list would make `every` vacuously true.
                ok: ev.orchTasks.length === seats.length
                    && ev.orchTasks.every((p) => {
                        const seat = p.state?.input?.subagent_type;
                        const echo = new RegExp(`REVIEW-SEAT:${seat}\\s+REVIEW-TOKEN:${tokens[seat]}\\b`);
                        return !!tokens[seat] && echo.test(String(p.state?.output ?? ""));
                    }),
                name: `exactly ${seats.length} task results reached the orchestrator and each carries ITS seat's token (no cross-wiring)`,
                detail: `${ev.orchTasks.length} task part(s): ` + ev.orchTasks.map((p) => `${p.state?.input?.subagent_type}:${/REVIEW-TOKEN:/.test(String(p.state?.output ?? "")) ? "echo ok" : "no echo"}`).join(" "),
            },
            {
                // The aggregate is the SCRIPTED model's payload: review-SHAPED, not
                // a valid `commit-review-result.v2` document (see the comment at
                // the mock's `orchestratorReply`). Only its delivery is asserted here.
                ok: !!aggregate && aggregate.schema === "commit-review-result.v2" && rootTaskPart?.state?.output?.includes(JSON.stringify(aggregate, null, 2).slice(0, 200)),
                name: "the orchestrator's aggregate reaches the root through the task output",
                detail: aggregate ? `verdict=${aggregate.verdict} keys=${Object.keys(aggregate.leaf_results ?? {}).join(",")}` : "no aggregate",
            },
            {
                // Non-empty guard: zero requests would make both `every` calls vacuously true.
                ok: ev.requests.length > 0 && ev.requests.length === ev.responses.length && ev.responses.every((s) => /^rt\d+-[0-9a-f]+$/.test(s.echo?.replace("REQTOKEN:", "") ?? "")) && ev.requests.every((q) => ev.responses.some((s) => s.reqtok === q.reqtok)),
                name: "every mock request has a response echoing its per-request token (non-empty, fully paired)",
                detail: `${ev.requests.length} request(s), ${ev.responses.length} response(s)`,
            },
        ],
    );

    // ── O4 concurrency ──
    const interval = (seat) => {
        const reqs = ev.leafRequests(seat);
        const seqs = new Set(reqs.map((q) => q.seq));
        const resps = ev.responses.filter((s) => seqs.has(s.seq));
        return { start: Math.min(...reqs.map((q) => q.t)), end: Math.max(...resps.map((s) => s.t)), reqs: reqs.length, resps: resps.length };
    };
    const iv = Object.fromEntries([SEAT.sec, SEAT.perf].map((seat) => [seat, interval(seat)]));
    const overlapMs = Math.min(iv[SEAT.sec].end, iv[SEAT.perf].end) - Math.max(iv[SEAT.sec].start, iv[SEAT.perf].start);
    const releases = ev.barrier.filter((b) => b.kind === "release");
    const peerReleased = [SEAT.sec, SEAT.perf].every((seat) => releases.some((b) => b.seat === seat && b.released_by === "peer"));
    const runtimeOverlap = (() => {
        const t = (seat) => ({ start: taskBySeat[seat]?.state?.time?.start, end: taskBySeat[seat]?.state?.time?.end });
        const a = t(SEAT.sec);
        const b = t(SEAT.perf);
        if (!a.start || !a.end || !b.start || !b.end) return "unavailable";
        return Math.min(a.end, b.end) - Math.max(a.start, b.start) > 0 ? `yes (${Math.min(a.end, b.end) - Math.max(a.start, b.start)}ms)` : "no";
    })();
    decide(
        ctx,
        "O4",
        "the two same-suffix seats execute concurrently (overlapping intervals)",
        [
            { ok: peerReleased, name: "the mock barrier released BOTH seats by peer arrival (not by timeout)", detail: releases.map((b) => `${b.seat}:${b.released_by} after ${b.waited_ms}ms`).join(" | ") },
            { ok: overlapMs > 0, name: "request intervals overlap (mock log)", detail: `${SEAT.sec} [${iv[SEAT.sec].start}..${iv[SEAT.sec].end}] ${SEAT.perf} [${iv[SEAT.perf].start}..${iv[SEAT.perf].end}] overlap=${overlapMs}ms` },
            { ok: runtimeOverlap !== "no" && runtimeOverlap !== "unavailable", name: "task-part time windows overlap (runtime export)", detail: runtimeOverlap },
            {
                ok: ev.responses.some((s) => (s.calls ?? []).filter((c) => c.name === "task").length === seats.length),
                name: "all three task calls were issued in ONE assistant message",
                detail: ev.responses.filter((s) => (s.calls ?? []).some((c) => c.name === "task")).map((s) => `#${s.seq}:${s.calls.length} call(s)`).join(" "),
            },
        ],
    );

    // ── O5 one prompt body for every seat ── (the shared comparison below)
    decide(ctx, "O5", "every declared seat receives the same system prompt as the shipped seat, byte for byte apart from the runtime's one model-identification line", promptParitySubs(col, r, ev, seats));

    // ── N3 disclosure (observation) ──
    const disc = (aggregate?.validation_notes ?? []).filter((n) => /session-model disclosure/.test(n));
    const entry = aggregate?.leaf_results?.[`tier1_${SEAT.fallback}`];
    const observed = {
        session_model_seats: aggregate?.session_model_seats,
        leaf_entry_inherits: entry?.inherits_session_model,
        leaf_entry_inherited_model: entry?.inherited_model,
        disclosure_lines: disc,
    };
    addCheck(
        ctx,
        "N3",
        "disclosure of the fallback seat and its inherited model (Decision 7.2)",
        "not-demonstrated",
        [
            `NOT DEMONSTRATED: the aggregate text is authored by the scripted model, so it cannot show that a real orchestrator would disclose.`,
            `observed in the scripted aggregate: session_model_seats=${JSON.stringify(observed.session_model_seats)}; leaf entry inherits_session_model=${observed.leaf_entry_inherits} inherited_model=${observed.leaf_entry_inherited_model}`,
            ...observed.disclosure_lines.map((l) => `scripted note: ${l}`),
            `factual basis (O2): ${SEAT.fallback} ran on the SESSION model ${SESSION_MODEL} (not the configured default ${DEFAULT_MODEL}) with no model key of its own.`,
        ],
        "informational",
    );
    ctx.facts.main = { ev, aggregate, tokens, iv, overlapMs, releases, runtimeOverlap, observed };
    return ev;
}

function assertN1(ctx, col, r, doctorAfter) {
    const ev = loadEvidence(col.out, [SEAT.fallback, SEAT.sec, SEAT.perf]);
    const { taskBySeat, aggregate } = ev;
    const part = taskBySeat[SEAT.perf];
    const unknown = /Unknown agent type: commit-reviewer-perf-audit is not a valid agent type/.test(String(part?.state?.error ?? ""));
    // The two refusals are INDEPENDENT checks. doctor must reject on its own
    // (non-zero exit AND the expected diagnostic: the managed-drift check naming
    // the drifted opencode.jsonc); the runtime's "Unknown agent type" error is
    // a separate check and can no longer carry the leg on its own.
    const doctorLine = doctorAfter.failLines.find((l) => /drifted-vs-render/.test(l) && /opencode\.jsonc/.test(l)) ?? "";
    const doctorRefuses = doctorAfter.exit !== 0 && doctorAfter.fails.includes("managed-drift") && !!doctorLine;
    decide(
        ctx,
        "N1",
        "a seat with no registered agent block is never silently reviewed",
        [
            {
                ok: doctorRefuses,
                name: "doctor independently refuses the tampered fixture (exit non-zero; managed-drift FAIL naming the drifted opencode.jsonc)",
                detail: `exit ${doctorAfter.exit}; FAIL: ${doctorAfter.fails.join(", ") || "(none)"} — ${oneLine(doctorLine, 200) || "(no drifted-vs-render line naming opencode.jsonc)"}`,
            },
            { ok: unknown, name: "the runtime independently refuses the seat", detail: oneLine(part?.state?.error, 200) },
            { ok: ev.leafRequests(SEAT.perf).length === 0, name: `${SEAT.perf} made ZERO model requests (no mock request carried its token)`, detail: modelLine(ev, SEAT.perf) },
            { ok: part?.state?.status === "error" && !part?.state?.metadata, name: `${SEAT.perf} task part errored, no child session`, detail: part ? `status=${part.state.status} error="${oneLine(part.state.error, 160)}"` : "no task part" },
            {
                ok: aggregate?.leaf_results?.[`tier1_${SEAT.perf}`]?.status === "task_error" && aggregate?.verdict === "blocked",
                name: "aggregate marks the seat task_error and the review blocked",
                detail: aggregate ? `verdict=${aggregate.verdict} entry=${JSON.stringify(aggregate.leaf_results?.[`tier1_${SEAT.perf}`]).slice(0, 160)}` : "no aggregate",
            },
            {
                ok: taskBySeat[SEAT.sec]?.state?.status === "completed" && taskBySeat[SEAT.fallback]?.state?.status === "completed",
                name: "the other two seats still completed",
                detail: `sec=${taskBySeat[SEAT.sec]?.state?.status} a=${taskBySeat[SEAT.fallback]?.state?.status}`,
            },
            {
                // Non-empty guard: with no request at all, `!some(...)` would be vacuously true.
                ok: ev.requests.length > 0 && !ev.requests.some((q) => q.seat === SEAT.perf && q.leaf_token),
                name: "requests were made, and none carried the perf-audit leaf token",
                detail: `${ev.requests.length} request(s) in total`,
            },
            noAutoReject(col),
        ],
    );
    ctx.facts.n1 = { ev, doctorAfter, doctorRefuses, unknown };
}

function assertN2(ctx, col, r, doctorAfter) {
    const ev = loadEvidence(col.out, [SEAT.fallback, SEAT.sec, SEAT.perf]);
    const { orchTasks, aggregate, orchParts } = ev;
    const notes = (aggregate?.validation_notes ?? []).join("\n");
    const readPart = orchParts.find((p) => p.type === "tool" && p.tool === "read");
    decide(
        ctx,
        "N2",
        "membership-inconsistent compiled artifact: the reference loader/doctor refuse it, and on the live path the artifact reaches the orchestrator intact and a refusal propagates to the root with zero dispatch (refusal SCRIPTED)",
        [
            {
                ok: doctorAfter.exit !== 0 && doctorAfter.fails.includes("review-roster") && /compiled roster on disk is unreadable/.test(doctorAfter.rosterLine),
                name: "the reference loader (via doctor) refuses the artifact before dispatch (exit non-zero; review-roster FAIL \"the compiled roster on disk is unreadable\")",
                detail: doctorAfter.failLines.find((l) => /review-roster FAIL/.test(l)) ?? doctorAfter.rosterLine,
            },
            { ok: readPart?.state?.status === "completed", name: "the orchestrator read the corrupted artifact through the real `read` tool", detail: readPart ? `status=${readPart.state.status} output chars=${String(readPart.state.output ?? "").length}` : "no read part" },
            { ok: orchTasks.length === 0, name: "ZERO task parts in the orchestrator session (nothing dispatched)", detail: `${orchTasks.length} task part(s)` },
            { ok: ev.requests.filter((q) => q.klass === "leaf").length === 0, name: "ZERO leaf model requests", detail: `${ev.requests.filter((q) => q.klass === "leaf").length} leaf request(s)` },
            {
                // The refusal below is the SCRIPTED model's payload (review-shaped, not a
                // valid `commit-review-result.v2` document); only its propagation is asserted.
                ok: aggregate?.verdict === "blocked" && /membership consistency/.test(notes) && notes.includes(SEAT.perf),
                name: "aggregate: blocked, names the membership inconsistency and the offending seat",
                detail: aggregate ? `verdict=${aggregate.verdict}; ${notes.split("\n").filter((l) => /active-tier leaves that are not|active seats that sit/.test(l)).join(" | ")}` : "no aggregate",
            },
            { ok: /no leaf was dispatched/.test(notes), name: "the refusal states that no leaf was dispatched" },
            {
                ok: /run `vh-agent-harness update`/.test(notes),
                name: "the refusal names the recovery (`vh-agent-harness update`)",
            },
            noAutoReject(col),
        ],
    );
    addCheck(
        ctx,
        "N2-label",
        "a REAL orchestrator model refuses on a membership-inconsistent artifact (the membership-consistency instruction)",
        "not-demonstrated",
        [
            `NOT DEMONSTRATED: the refusal returned in N2 is authored by the scripted model, so N2 cannot show that a real orchestrator would refuse.`,
            `What N2 does prove: the corrupted artifact reaches the orchestrator intact through the real runtime (read tool), and a refusal return value propagates to the root as a blocked review with zero dispatch.`,
        ],
        "informational",
    );
    ctx.facts.n2 = { ev, doctorAfter, aggregate };
}

// ═══════════════════════════════════════════════════════════════════════════
// HOST: in-process mock self-tests (S2a, S2b)
// ═══════════════════════════════════════════════════════════════════════════

async function mockSelfTests(ctx) {
    process.env.MOCK_QUIET = "1"; // the JSONL logs in the run directory are the record
    const logFile = path.join(ctx.runDir, "mock-selftest.jsonl");
    fs.rmSync(logFile, { force: true });
    const mock = await mockMod.startMock({ log: logFile, barrierSeats: [], turnDelayMs: 10 });
    try {
        const bashTool = [{ type: "function", function: { name: "bash", parameters: { type: "object", properties: { command: { type: "string" } } } } }];
        // A leaf on its SECOND turn (one tool result already in the conversation):
        // the scripted leaf answers with its review-shaped verdict text.
        const body = (extra) => ({
            model: DEFAULT_MODEL,
            tools: bashTool,
            messages: [
                { role: "system", content: `${mockMod.LEAF_MARKER}\n${mockMod.LEAF_BODY_MARKER}` },
                { role: "user", content: `REVIEW-SEAT:${SEAT.sec} TOKEN:lt-selftest\n\nselftest` },
                { role: "assistant", content: null, tool_calls: [{ id: "call_selftest", type: "function", function: { name: "bash", arguments: JSON.stringify({ command: "git diff --cached --stat" }) } }] },
                { role: "tool", tool_call_id: "call_selftest", content: " src/app.py | 4 ++++\n 1 file changed, 4 insertions(+)\n" },
            ],
            ...extra,
        });
        const post = async (payload) => {
            const res = await fetch(`http://127.0.0.1:${mock.port}/v1/chat/completions`, { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify(payload) });
            return { status: res.status, text: await res.text() };
        };
        const plain = await post(body({ stream: false }));
        const plainJson = JSON.parse(plain.text);
        const models = await fetch(`http://127.0.0.1:${mock.port}/v1/models`);
        const health = await fetch(`http://127.0.0.1:${mock.port}/healthz`);
        const stream = await post(body({ stream: true }));
        const sse = stream.text.split("\n").filter((l) => l.startsWith("data: ") && !l.includes("[DONE]")).map((l) => JSON.parse(l.slice(6)));
        const streamText = sse.map((c) => c.choices?.[0]?.delta?.content ?? "").join("");
        const reqtok = (plainJson.choices?.[0]?.message?.content ?? "").match(/REQTOKEN:(rt\d+-[0-9a-f]+)/)?.[1] ?? null;
        // The mock keeps every request's full system prompt beside its log
        // (system/<seq>.txt) and logs its sha256 — the pair O5 compares byte
        // for byte. Prove the pair exists for THIS request before any
        // scenario relies on it: the file is present and hashes to the value
        // the log carries for that seq.
        const logged = readJsonl(logFile).find((r) => r.ev === "request" && r.reqtok === reqtok) ?? null;
        const keptFile = logged ? path.join(path.dirname(logFile), "system", `${logged.seq}.txt`) : null;
        const keptHash = keptFile && fs.existsSync(keptFile) ? sha256(keptFile) : null;
        decide(
            ctx,
            "S2a-mock-direct",
            "the mock answers a direct HTTP request and echoes its per-request token",
            [
                { ok: health.status === 200, name: "GET /healthz -> 200" },
                { ok: models.status === 200 && JSON.parse(await models.text()).data.map((m) => m.id).join(",") === MODELS.join(","), name: `GET /v1/models lists ${MODELS.join(",")}` },
                { ok: plain.status === 200 && plainJson.model === DEFAULT_MODEL, name: `POST /v1/chat/completions (non-stream) -> 200`, detail: `status=${plain.status} model=${plainJson.model}` },
                { ok: /REVIEW-SEAT:commit-reviewer-sec-audit REVIEW-TOKEN:lt-selftest REQTOKEN:rt\d+-[0-9a-f]+/.test(plainJson.choices?.[0]?.message?.content ?? "") && /"schema_version": 2/.test(plainJson.choices?.[0]?.message?.content ?? ""), name: "reply is the review-shaped v2 verdict and echoes seat, leaf token and request token", detail: oneLine((plainJson.choices?.[0]?.message?.content ?? "").match(/REVIEW-SEAT:[^\n]*/), 140) },
                { ok: stream.status === 200 && /REQTOKEN:rt\d+-[0-9a-f]+/.test(streamText) && sse.at(-1)?.choices?.[0]?.finish_reason === "stop", name: "POST /v1/chat/completions (SSE stream) -> 200 with token + finish_reason stop", detail: oneLine(streamText, 120) },
                { ok: !!reqtok && readJsonl(logFile).some((r) => r.ev === "request" && r.reqtok === reqtok) && readJsonl(logFile).some((r) => r.ev === "response" && r.reqtok === reqtok), name: "the request and response are logged under the same reqtok", detail: `reqtok=${reqtok}` },
                {
                    ok: !!logged && !!keptHash && keptHash === logged.system_sha256,
                    name: `system/<seq>.txt exists for the self-test request and hashes to the logged system_sha256`,
                    detail: logged ? `system/${logged.seq}.txt ${keptHash ? "present" : "ABSENT"}; file sha256 ${String(keptHash ?? "-").slice(7, 19)} vs logged ${String(logged.system_sha256 ?? "-").slice(7, 19)} (${logged.system_chars} chars)` : `no request record for reqtok=${reqtok}`,
                },
            ],
        );
    } finally {
        await mock.close();
    }

    // S2b: a lone barrier seat must be released by TIMEOUT, not hang.
    const logB = path.join(ctx.runDir, "barrier-selftest.jsonl");
    fs.rmSync(logB, { force: true });
    const mockB = await mockMod.startMock({ log: logB, barrierTimeoutMs: 400, turnDelayMs: 10 });
    try {
        const t0 = Date.now();
        const res = await fetch(`http://127.0.0.1:${mockB.port}/v1/chat/completions`, {
            method: "POST",
            headers: { "content-type": "application/json" },
            body: JSON.stringify({
                model: SEAT_MODEL[SEAT.sec],
                stream: false,
                messages: [
                    { role: "system", content: mockMod.LEAF_MARKER },
                    { role: "user", content: `REVIEW-SEAT:${SEAT.sec} TOKEN:lt-b\n\nselftest` },
                ],
                tools: [{ type: "function", function: { name: "bash", parameters: { type: "object" } } }],
            }),
        });
        const elapsed = Date.now() - t0;
        const recs = readJsonl(logB);
        const release = recs.find((r) => r.ev === "barrier" && r.kind === "release");
        decide(ctx, "S2b-barrier-timeout", "a lone barrier seat is released by TIMEOUT (a non-parallel run fails instead of hanging)", [
            { ok: res.status === 200, name: "request completed", detail: `${res.status} after ${elapsed}ms` },
            { ok: elapsed >= 400 && elapsed < 5000, name: "held for at least the barrier timeout, then released", detail: `${elapsed}ms (timeout 400ms)` },
            { ok: release?.released_by === "timeout", name: "logged released_by: timeout", detail: JSON.stringify(release ?? null) },
        ]);
    } finally {
        await mockB.close();
    }
}

// ═══════════════════════════════════════════════════════════════════════════
// HOST: receipt
// ═══════════════════════════════════════════════════════════════════════════

function fence(id, name, check) {
    const map = { proven: ["proven", "proven"], failed: ["failed", "skipped"], skipped: ["inconclusive", "skipped"], "not-demonstrated": ["inconclusive", "not-demonstrable"], observed: ["inconclusive", "skipped"] };
    const [verdict, result] = map[check?.status] ?? ["inconclusive", "skipped"];
    return ["```behavioral-closure", `verdict: ${verdict}`, `path: ${name} (check ${id}; ${LABEL})`, `verifier: tests/e2e/review-roster-canary/run-e2e.mjs check ${id}`, `command: make test-e2e-review-roster`, `result: ${result}`, "```"].join("\n");
}

function mockExcerpt(mock, seats) {
    const reqBySeq = Object.fromEntries(mock.filter((r) => r.ev === "request").map((r) => [r.seq, r]));
    const out = [];
    for (const r of mock) {
        if (r.ev === "request") {
            out.push(
                `#${r.seq} REQ  model=${r.model} class=${r.klass} seat=${r.seat ?? "-"} turn=${r.turn} leaf_token=${r.leaf_token ?? "-"} reqtok=${r.reqtok} ` +
                    `markers: orchestrator=${r.markers?.orchestrator_prompt} leaf=${r.markers?.leaf_prompt} leaf_body=${r.markers?.leaf_body} frontmatter=${r.system_starts_with_frontmatter} system_chars=${r.system_chars} system_sha256=${String(r.system_sha256 ?? "-").slice(7, 19)}`,
            );
        } else if (r.ev === "response") {
            const q = reqBySeq[r.seq];
            out.push(
                `#${r.seq} RES  status=${r.status} finish=${r.finish} model=${q?.model} calls=${JSON.stringify(r.calls ?? [])} ` +
                    `dispatch=${JSON.stringify(r.dispatch ?? [])} tool_ok=${r.tool_ok ?? "-"} barrier=${JSON.stringify(r.barrier ?? null)} note="${r.note}"`,
            );
        } else if (r.ev === "barrier") {
            out.push(`   BARRIER ${r.kind} seat=${r.seat} released_by=${r.released_by ?? "-"} waited_ms=${r.waited_ms ?? "-"}`);
        } else if (r.ev === "error") {
            out.push(`   ERROR ${JSON.stringify(r)}`);
        }
    }
    return out;
}

function excerpt(lines, n = 4000) {
    const text = lines.join("\n");
    return text.length > n ? text.slice(0, n) + `\n… (${text.length - n} more chars in the run directory)` : text;
}

// The harness-binary line, computed from what this run actually did. A stale
// bin/ must never be described as "built from this tree".
function binaryLine(f) {
    const sha = f.harnessSha256 ? `sha256 \`${f.harnessSha256}\`` : "(no binary on disk)";
    if (f.build?.outcome === "built") return `- harness binary: \`bin/vh-agent-harness\` built by \`make build\` from this tree IN THIS RUN (exit ${f.build.exit}, ${f.build.ms}ms) — \`${f.harnessVersion}\`, ${sha}`;
    if (f.build?.outcome === "failed") return `- harness binary: \`make build\` FAILED (exit ${f.build.exit}); the pre-existing \`bin/vh-agent-harness\` (${sha}) was NOT rebuilt and NOT used — nothing was rendered after the failure.`;
    if (f.build?.outcome === "reused") return `- harness binary: \`bin/vh-agent-harness\` REUSED (\`--skip-build\`): a PRE-EXISTING binary, NOT built by this run — \`${f.harnessVersion}\`, ${sha}. This run is not bound to the tree by a build.`;
    if (f.build?.outcome === "not-attempted") return "- harness binary: NOT built and NOT used in this run (it stopped in the S0 preflight); a pre-existing `bin/vh-agent-harness`, if any, is not evidence for this run.";
    return `- harness binary: \`${f.harnessVersion}\`, ${sha}`;
}

// Report only: the per-seat system-prompt head from THIS run's mock log. The
// values are asserted elsewhere — O3 (no seat opens with YAML frontmatter)
// and O5 (every seat receives the same prompt body) — so this sentence only
// records what was observed, it never decides anything.
function frontmatterObservation(bySeat) {
    const seats = Object.keys(bySeat);
    if (seats.length === 0) return "system-prompt head per seat: no leaf request was logged in this run, so nothing was observed.";
    const values = seats.map((seat) => {
        const s = bySeat[seat];
        const chars = [...s.chars].sort((a, b) => a - b).join("/");
        return `${seat}: ${s.frontmatter}/${s.requests} request(s) open with YAML frontmatter (${chars} system chars)`;
    });
    const reading = seats.every((id) => bySeat[id].frontmatter === 0) ? "no seat's system prompt opens with YAML frontmatter (asserted by O3)" : "some seat's system prompt opens with YAML frontmatter (O3 FAILED)";
    return `system-prompt head per seat, from the mock log: ${values.join("; ")} — ${reading}.`;
}

function writeReceipt(ctx) {
    const { facts, steps, checks } = ctx;
    const f = facts;
    const required = checks.filter((c) => c.severity === "required");
    const failed = required.filter((c) => c.status !== "proven");
    const pass = required.filter((c) => c.status === "proven");
    const suiteStatus = f.suiteStatus ?? [];
    const L = [];
    L.push(`# H2 canary verification receipt — review-roster mechanics (${LABEL})`, "");
    L.push(`Evidence label: **${LABEL}**. The runtime is the real OpenCode ${OPENCODE_VERSION}; every "model" is the scripted mock (\`mock-llm-server.mjs\`). Zero real or paid model calls; the container has no network.`, "");
    L.push(`- run directory: \`${path.relative(REPO, ctx.runDir)}\``);
    L.push(`- generated: ${new Date().toISOString()} (run stamp ${ctx.stamp})`);
    L.push(`- scope: ${ctx.opts.only ? `PARTIAL — scenarios ${ctx.opts.only.join(",")}` : "full (smoke, main, n1, n2, retention)"}`);
    L.push(`- result: **${failed.length ? "FAIL" : "PASS"}** — ${pass.length}/${required.length} required checks proven; ${checks.filter((c) => c.severity !== "required").length} informational${f.build?.outcome === "reused" ? " — BINARY REUSED (--skip-build): no build ran in this run, so nothing here binds bin/vh-agent-harness to the tree" : ""}`);
    // An early stop (set by the paths that return before the scenario loop
    // ends): say which stage was reached, and that the fixed list was NOT
    // exhausted — the fraction above counts only the checks recorded so far.
    if (f.stopped) L.push(`- STOPPED at ${f.stopped.stage}: ${oneLine(f.stopped.error, 300)} — every required check of the fixed list not recorded below was NOT RUN (neither proven nor failed); the exit status is 1.`);
    L.push("", "## Revision binding", "");
    L.push(`- harness repo HEAD: \`${f.head}\``);
    L.push(
        suiteStatus.length
            ? `- tree state (suite files, from \`git status --porcelain\`): ${suiteStatus.length} of ${SUITE_FILES.length} UNCOMMITTED in the working tree — ${suiteStatus.map((l) => `\`${l}\``).join(", ")}; the digests below bind the assessed bytes, not a commit.`
            : `- tree state (suite files, from \`git status --porcelain\`): all ${SUITE_FILES.length} suite files are clean against HEAD.`,
    );
    L.push(
        `- tree state (build inputs — \`git status --porcelain -- ${BUILD_INPUT_PATHS.join(" ")}\`): ${(f.buildInputStatus ?? []).length ? (f.buildInputStatus ?? []).map((l) => `\`${l}\``).join(", ") : "clean"}`,
    );
    L.push(binaryLine(f));
    // A run that stopped at S0-build (or never selected a fixture scenario)
    // rendered no fixture; say so instead of printing placeholder dashes.
    L.push(
        f.mainFixtureHead
            ? `- fixture git HEAD (main): \`${f.mainFixtureHead}\` (${f.mainCommits ?? "-"} commits + one staged change)`
            : "- fixture: NOT rendered in this run (no scenario rendered a fixture)",
    );
    L.push("", "| file | git hash-object |", "|---|---|");
    for (const [file, digest] of Object.entries(f.digests)) L.push(`| \`${file}\` | \`${digest}\` |`);
    L.push("", "## Runtime + toolchain", "");
    L.push(`- image: \`${IMAGE_TAG}\``);
    L.push(
        `- models: the configured default is \`${PROVIDER}/${DEFAULT_MODEL}\`; the root session is started with \`--model ${PROVIDER}/${SESSION_MODEL}\` — a DIFFERENT model, so an unresolved seat that inherits the session model is distinguishable from one that falls back to the configured default (a default fallback shows \`${DEFAULT_MODEL}\` on the wire and FAILS O2); bound seats run \`${PROVIDER}/${SEAT_MODEL[SEAT.sec]}\` and \`${PROVIDER}/${SEAT_MODEL[SEAT.perf]}\``,
    );
    L.push(`- Dockerfile pin (the single source the tag and the version assertions derive from): \`OPENCODE_VERSION=${OPENCODE_VERSION}\`, \`OPENCODE_ASSET_SHA256=${OPENCODE_ASSET_SHA256}\``);
    // The image facts exist only once the image stage completed. A run that
    // stopped earlier (a failed `make build`) must say "not observed" rather
    // than print `undefined` or an empty list.
    if (f.imageId) {
        L.push(`- image digest (docker image Id): \`${f.imageId}\``);
        L.push(`- image labels: ${Object.entries(f.imageLabels ?? {})
            .filter(([k]) => k.startsWith("canary."))
            .map(([k, v]) => `${k}=${v}`)
            .join("; ")}`);
        L.push(`- \`opencode --version\` inside the container: \`${f.containerVersions?.opencode ?? "-"}\``);
        L.push(`- container: ${Object.entries(f.containerVersions ?? {})
            .filter(([k]) => k !== "opencode")
            .map(([k, v]) => `${k} ${v}`)
            .join(", ")}`);
    } else {
        L.push("- image digest, image labels, `opencode --version` in the container, and the container toolchain: NOT observed in this run (no image stage completed); nothing in this receipt binds the image");
    }
    L.push(`- host: ${Object.entries(f.hostVersions ?? {})
        .map(([k, v]) => `${k} ${v}`)
        .join(", ")}`);
    L.push(`- network: \`--network none\`; \`OPENCODE_DISABLE_MODELS_FETCH=1\`; mock on 127.0.0.1 inside the container`);
    L.push("", "## Stages", "");
    L.push("| stage | command | exit | duration | outcome |", "|---|---|---|---|---|");
    for (const s of steps) L.push(`| ${s.label} | \`${trim(s.command, 300)}\` | ${s.exit} | ${s.ms}ms | ${oneLine(s.outcome, 200)} |`);
    L.push("", "## Checks", "");
    for (const c of checks) {
        L.push(`### ${c.id} — ${c.name} — **${c.status.toUpperCase()}**${c.severity === "informational" ? " (informational)" : ""}`, "");
        for (const line of c.evidence) L.push(`- ${line}`);
        L.push("");
    }
    if (f.main?.ev) {
        const ev = f.main.ev;
        L.push("## Evidence excerpts — main scenario", "");
        L.push("### Mock log (every request/response, in order)", "", "```text", excerpt(mockExcerpt(ev.mock)), "```", "");
        L.push(
            "### Root JSON stream — `tool_use` line (the root session's `task` part; child sessions' parts are NOT streamed by `opencode run --format json`)",
            "",
            "```json",
            excerpt([JSON.stringify(
                ev.rootTaskPart
                    ? {
                          tool: ev.rootTaskPart.tool,
                          status: ev.rootTaskPart.state?.status,
                          input: { subagent_type: ev.rootTaskPart.state?.input?.subagent_type, description: ev.rootTaskPart.state?.input?.description },
                          metadata: ev.rootTaskPart.state?.metadata,
                          output_head: trim(ev.rootTaskPart.state?.output, 1600),
                      }
                    : null,
                null,
                2,
            )]),
            "```",
            "",
        );
        L.push("### Orchestrator export — task parts", "", "```json", excerpt([JSON.stringify(ev.orchTasks.map((p) => ({ seat: p.state?.input?.subagent_type, status: p.state?.status, sessionId: p.state?.metadata?.sessionId, model: p.state?.metadata?.model, time: p.state?.time, output_tail: trim(String(p.state?.output ?? "").slice(-260), 260) })), null, 2)]), "```", "");
        L.push("### Leaf exports — session identity and model", "", "```json", excerpt([JSON.stringify(Object.fromEntries(Object.entries(ev.leafExports).map(([seat, exp]) => [seat, exp ? { id: exp.info?.id, agent: exp.info?.agent, parentID: exp.info?.parentID, model: exp.info?.model, assistant_models: [...new Set(ev.assistantMsgs(exp).map((m) => `${m.info.providerID}/${m.info.modelID}`))] } : null])), null, 2)]), "```", "");
        L.push("### Orchestrator aggregate (as delivered to the root through the task output)", "", "```json", excerpt([JSON.stringify(f.main.aggregate, null, 2)], 3200), "```", "");
    }
    if (f.n1?.ev) {
        L.push("## Evidence excerpts — N1 (unregistered seat)", "", "```text", ...mockExcerpt(f.n1.ev.mock).filter((l) => !l.startsWith("#") || /REQ/.test(l) || /task_error|dispatch|note="(aggregate|dispatch)/.test(l)), "```", "", "```json", excerpt([JSON.stringify(f.n1.ev.orchTasks.map((p) => ({ seat: p.state?.input?.subagent_type, status: p.state?.status, error: p.state?.error, sessionId: p.state?.metadata?.sessionId })), null, 2)]), "```", "", `doctor after tamper: exit ${f.n1.doctorAfter.exit}, FAIL: ${f.n1.doctorAfter.fails.join(", ") || "(none)"} — ${f.n1.doctorAfter.rosterLine}`, "");
    }
    if (f.n2?.ev) {
        L.push("## Evidence excerpts — N2 (membership-inconsistent artifact)", "", "```text", ...mockExcerpt(f.n2.ev.mock), "```", "", `doctor after tamper: exit ${f.n2.doctorAfter.exit}, FAIL: ${f.n2.doctorAfter.fails.join(", ") || "(none)"} — ${f.n2.doctorAfter.rosterLine}`, "", "```json", excerpt([JSON.stringify(f.n2.aggregate, null, 2)], 2400), "```", "");
    }
    // One fence per crux. N2 is split on purpose: the loader/doctor refusal and
    // the live delivery/refusal channel are mechanics this suite can prove; that
    // a REAL model would refuse is not demonstrable with a scripted model.
    const byId = Object.fromEntries(checks.map((c) => [c.id, c]));
    const cruxes = [
        ["O1", "declared seats are dispatched by FULL agent ID with distinct sessions"],
        ["O2", "each seat runs on its bound model; an unresolved seat inherits the calling session's model (session-model, distinguishable from the configured default)"],
        ["O3", "the seat prompt is delivered and every result is attributed to the seat it was requested from; no seat's system prompt opens with raw YAML frontmatter"],
        ["O4", "two same-suffix seats execute concurrently (overlapping intervals)"],
        ["O5", "every declared seat receives the same system prompt as the shipped seat, byte for byte apart from the runtime's one model-identification line"],
        ["O6", "with no declared seat the generated leaf prompt is retained as it is — never removed, quiet, doctor HEALTHY, diff clean — and the dry-run says so once"],
        ["O7", "a dormant copy is not refreshed; re-declaring a seat refreshes it from the live leaf prompt without a foreign-file refusal, and every seat receives the same system prompt again"],
        ["N1", "an unregistered seat is never silently reviewed (refused before dispatch, or the runtime fails the task)"],
        ["N2", "a membership-inconsistent compiled artifact is refused by the reference loader/doctor, and on the live path a refusal propagates to the root with zero dispatch (refusal SCRIPTED)"],
        ["N2-label", "a REAL orchestrator model refuses on a membership-inconsistent artifact"],
        ["N3", "the orchestrator's output names the fallback seat and its inherited model (Decision 7.2)"],
    ];
    L.push("## Behavioral closure", "", ...cruxes.flatMap(([id, name]) => [fence(id, name, byId[id]), ""]));
    if (f.observations?.length) L.push("## Observations (report only — the values are asserted by the checks above)", "", ...f.observations.map((o) => `- ${o}`), "");
    fs.writeFileSync(path.join(ctx.runDir, "receipt.md"), L.join("\n") + "\n");
    return path.join(ctx.runDir, "receipt.md");
}

// ═══════════════════════════════════════════════════════════════════════════
// main
// ═══════════════════════════════════════════════════════════════════════════

function parseArgs(argv) {
    const opts = { skipBuild: false, only: null, barrierMs: 20000, rebuildImage: false };
    for (let i = 0; i < argv.length; i++) {
        const a = argv[i];
        if (a === "--skip-build") opts.skipBuild = true;
        else if (a === "--rebuild-image") opts.rebuildImage = true;
        else if (a === "--barrier-ms") opts.barrierMs = Number(argv[++i]);
        else if (a === "--only") opts.only = String(argv[++i])
            .split(",")
            .filter(Boolean);
        else if (a === "-h" || a === "--help") opts.help = true;
    }
    return opts;
}

async function hostMain(opts) {
    const ctx = { stamp: stamp(), runDir: path.join(RUNS_ROOT, `${stamp()}-${process.pid}`), opts, steps: [], checks: [], facts: { observations: [] } };
    // Fixtures and evidence stay under the repo (repo-scoped tmp/ by rule).
    // CANARY_RUNS_DIR may relocate the run root, but only inside the repo.
    if (!RUNS_ROOT.startsWith(REPO + path.sep)) {
        process.stdout.write(`CANARY_RUNS_DIR must resolve INSIDE the repo (${REPO}); got ${RUNS_ROOT}. The default is tmp/agent-runs/review-roster-canary/runs.\n`);
        return 2;
    }
    fs.mkdirSync(ctx.runDir, { recursive: true });
    const { steps, facts } = ctx;
    const say = (s) => process.stdout.write(`${s}\n`);
    say(`review-roster canary — ${LABEL}\nrun directory: ${path.relative(REPO, ctx.runDir)}`);

    // ── S0 preflight ──
    say("\n== S0 preflight ==");
    const docker = run(steps, "S0-docker", "docker", ["version", "--format", "{{.Server.Version}}"]);
    // The revision binding needs no Docker and is taken FIRST, so a receipt
    // written when the run stops just below (Docker unavailable) still binds
    // the bytes it assessed instead of crashing on missing facts.
    facts.head = spawnSync("git", ["rev-parse", "HEAD"], { cwd: REPO, encoding: "utf8" }).stdout.trim();
    const ver = (cmd, args) => oneLine(spawnSync(cmd, args, { cwd: REPO, encoding: "utf8" }).stdout, 80);
    facts.hostVersions = {
        docker: docker.exit === 0 ? ver("docker", ["version", "--format", "{{.Client.Version}} / {{.Server.Version}}"]) : `unavailable (docker version exit ${docker.exit})`,
        node: ver("node", ["--version"]),
        go: ver("go", ["version"]),
        git: ver("git", ["--version"]),
        python3: ver("python3", ["--version"]),
        make: ver("make", ["--version"]),
    };
    facts.digests = {};
    for (const file of SUITE_FILES) {
        const full = path.join(REPO, file);
        facts.digests[file] = fs.existsSync(full) ? spawnSync("git", ["hash-object", file], { cwd: REPO, encoding: "utf8" }).stdout.trim() : "(missing)";
    }
    // The tree state that produced the binary: the suite files plus the embed
    // roots and build inputs. A dirty build input is recorded, not judged.
    facts.suiteStatus = gitStatusPorcelain(SUITE_FILES);
    facts.buildInputStatus = gitStatusPorcelain(BUILD_INPUT_PATHS);
    say(`HEAD ${facts.head}; host: ${Object.entries(facts.hostVersions)
        .map(([k, v]) => `${k} ${v}`)
        .join(", ")}`);
    say(`suite files uncommitted: ${facts.suiteStatus.length}/${SUITE_FILES.length}; build inputs: ${facts.buildInputStatus.length ? facts.buildInputStatus.join(" · ") : "clean"}`);
    // Fail CLOSED, with a receipt: the stage reached and the error go on disk.
    if (docker.exit !== 0) {
        facts.stopped = { stage: "S0-docker", error: `docker version exit ${docker.exit} — ${oneLine((docker.stderr || docker.stdout || "").trim(), 200)}` };
        facts.build = { outcome: "not-attempted" };
        addCheck(ctx, "S0-docker", "docker is available", "failed", [facts.stopped.error, "the run stopped here: no build, no image, no fixture — nothing after the S0 preflight was run."]);
        writeReceipt(ctx);
        say(`\nSTOPPED at S0-docker — receipt: ${path.relative(REPO, path.join(ctx.runDir, "receipt.md"))}`);
        return 1;
    }

    // ── S0 harness build: a REQUIRED check on normal runs ──
    // The fixture binary must come from THIS tree. A failed `make build` stops
    // the run here — a stale bin/vh-agent-harness left by an earlier build can
    // never stand in for it, and no fixture is rendered after the failure.
    say("\n== S0 harness build ==");
    const binaryBefore = fs.existsSync(HARNESS) ? sha256(HARNESS).replace("sha256:", "").slice(0, 32) + "…" : null;
    const build = opts.skipBuild ? null : run(steps, "S0-make-build", "make", ["build"], { cwd: REPO, timeout: 600000 });
    facts.harnessVersion = oneLine(spawnSync(HARNESS, ["version"], { cwd: REPO, encoding: "utf8" }).stdout, 120) || "(no version output)";
    facts.harnessSha256 = fs.existsSync(HARNESS) ? sha256(HARNESS).replace("sha256:", "").slice(0, 32) + "…" : null;
    if (build && build.exit !== 0) {
        facts.build = { outcome: "failed", exit: build.exit, ms: build.ms };
        facts.stopped = { stage: "S0-make-build", error: `make build exit ${build.exit} — ${tailLines(build.stderr || build.stdout, 2)}` };
        addCheck(
            ctx,
            "S0-build",
            "`make build` succeeds from this tree (the fixture binary is built by THIS run)",
            "failed",
            [
                `FAIL make build exit ${build.exit} after ${build.ms}ms — ${tailLines(build.stderr || build.stdout, 4)}`,
                `the pre-existing bin/vh-agent-harness ${binaryBefore ? `(sha256 ${binaryBefore}) ` : ""}was NOT rebuilt and is NOT used; no fixture was rendered.`,
                `build-input tree state: ${facts.buildInputStatus.length ? facts.buildInputStatus.join(" · ") : "clean"}`,
            ],
        );
        writeReceipt(ctx);
        say(`\nmake build FAILED (exit ${build.exit}) — stopping before any fixture is rendered; receipt: ${path.relative(REPO, path.join(ctx.runDir, "receipt.md"))}`);
        return 1;
    }
    if (build) {
        facts.build = { outcome: "built", exit: build.exit, ms: build.ms };
        decide(ctx, "S0-build", "`make build` succeeds from this tree (the fixture binary is built by THIS run)", [
            { ok: build.exit === 0, name: "make build exit 0", detail: `exit ${build.exit} in ${build.ms}ms — ${oneLine(build.step.outcome, 160)}` },
            { ok: !!facts.harnessSha256, name: "bin/vh-agent-harness exists after the build", detail: `sha256 ${facts.harnessSha256}` },
            { ok: !/no version output/.test(facts.harnessVersion), name: "the freshly built binary answers `version`", detail: facts.harnessVersion },
            { ok: Array.isArray(facts.buildInputStatus), name: "build-input tree state recorded (Revision binding; a recorded fact, not a pass/fail condition)", detail: facts.buildInputStatus.length ? `${facts.buildInputStatus.length} uncommitted build-input path(s): ${facts.buildInputStatus.join(" · ")}` : "clean" },
        ]);
        say(`bin/vh-agent-harness: ${facts.harnessVersion} (built in this run; sha256 ${facts.harnessSha256})`);
    } else {
        facts.build = { outcome: "reused" };
        addCheck(
            ctx,
            "S0-build",
            "binary REUSED (--skip-build): this run did NOT build bin/vh-agent-harness, so it is not bound to the tree by a build",
            "skipped",
            [`pre-existing bin/vh-agent-harness: ${facts.harnessVersion}, sha256 ${facts.harnessSha256 ?? "(none)"}`, `build-input tree state (NOT bound to this binary): ${facts.buildInputStatus.length ? facts.buildInputStatus.join(" · ") : "clean"}`],
            "informational",
        );
        say(`bin/vh-agent-harness: ${facts.harnessVersion} (REUSED via --skip-build — not built by this run)`);
    }

    // ── S1 image ──
    say("\n== S1 image ==");
    const imageArgs = ["image", "inspect", IMAGE_TAG, "--format", "{{.Id}}"];
    let imageId = opts.rebuildImage ? "" : spawnSync("docker", imageArgs, { encoding: "utf8" }).stdout.trim();
    if (!imageId) {
        const imageBuild = run(steps, "S1-image-build", "docker", ["build", "-t", IMAGE_TAG, "-f", "tests/e2e/review-roster-canary/Dockerfile", "tests/e2e/review-roster-canary"], { cwd: REPO, timeout: 1500000 });
        imageId = imageBuild.exit === 0 ? spawnSync("docker", imageArgs, { encoding: "utf8" }).stdout.trim() : "";
    }
    const labels = spawnSync("docker", ["image", "inspect", IMAGE_TAG, "--format", "{{json .Config.Labels}}"], { encoding: "utf8" }).stdout.trim();
    try {
        facts.imageLabels = JSON.parse(labels);
    } catch {
        facts.imageLabels = {};
    }
    facts.imageId = imageId || "(none)";
    const versionInImage = run(steps, "S1-opencode-version", "docker", ["run", "--rm", "--network", "none", IMAGE_TAG, "opencode", "--version"], { timeout: 120000 });
    const toolchain = spawnSync(
        "docker",
        ["run", "--rm", "--network", "none", IMAGE_TAG, "sh", "-c", "opencode --version; node --version; git --version; python3 --version; rg --version | head -1; cat /etc/debian_version"],
        { encoding: "utf8", timeout: 120000 },
    );
    const tl = (toolchain.stdout ?? "").split("\n").map((l) => l.trim()).filter(Boolean);
    facts.containerVersions = { opencode: tl[0] ?? "?", node: tl[1] ?? "?", git: tl[2] ?? "?", python3: tl[3] ?? "?", ripgrep: tl[4] ?? "?", debian: tl[5] ?? "?" };
    say(`image ${facts.imageId}; container: ${Object.entries(facts.containerVersions)
        .map(([k, v]) => `${k} ${v}`)
        .join(", ")}`);
    // The image must carry the Dockerfile's CURRENT pin: a stale image reusing
    // the tag (same version, different asset sha) fails here, naming the remedy.
    const labelVersion = facts.imageLabels?.["canary.opencode.version"];
    const labelSha = facts.imageLabels?.["canary.opencode.asset.sha256"];
    decide(ctx, "S1-image", `the image builds and carries the Dockerfile pin; \`opencode --version\` prints ${OPENCODE_VERSION} inside it`, [
        { ok: !!imageId, name: "image present", detail: facts.imageId },
        { ok: versionInImage.exit === 0 && versionInImage.stdout.trim() === OPENCODE_VERSION, name: `opencode --version = ${OPENCODE_VERSION}`, detail: oneLine(versionInImage.stdout, 60) },
        { ok: labelVersion === OPENCODE_VERSION && labelSha === OPENCODE_ASSET_SHA256, name: "image labels match the Dockerfile pin (version + asset sha256)", detail: `image: version=${labelVersion} sha=${labelSha ? labelSha.slice(0, 12) + "…" : "-"}; Dockerfile: version=${OPENCODE_VERSION} sha=${OPENCODE_ASSET_SHA256.slice(0, 12)}…${labelVersion === OPENCODE_VERSION && labelSha === OPENCODE_ASSET_SHA256 ? "" : " — rebuild with --rebuild-image"}` },
        { ok: facts.containerVersions.node.startsWith("v") && /\d/.test(facts.containerVersions.git) && /Python/.test(facts.containerVersions.python3), name: "node, git and python3 are in the image", detail: `node ${facts.containerVersions.node}, ${facts.containerVersions.git}, ${facts.containerVersions.python3}` },
    ]);

    // ── S2a/S2b mock self-tests (host, in-process) ──
    say("\n== S2 mock self-tests ==");
    await mockSelfTests(ctx);

    // ── scenarios ──
    const selected = (name) => !opts.only || opts.only.includes(name);
    const scenarios = SCENARIOS.filter(selected);

    for (const scenario of scenarios) {
        say(`\n== scenario ${scenario} ==`);
        const dir = path.join(ctx.runDir, scenario);
        fs.mkdirSync(dir, { recursive: true });
        const barrierMs = scenario === "main" ? opts.barrierMs : Math.min(opts.barrierMs, 3000);
        if (scenario === "smoke") {
            const col = dockerCollect(ctx, dir, scenario, barrierMs, 90000);
            assertSmoke(ctx, col);
            continue;
        }
        // Fail CLOSED, with a receipt: an exception that escapes the rendering
        // (e.g. an `install` that exits non-zero and leaves no profile) must
        // still leave the stage table, the digests and the error on disk,
        // instead of a bare stack trace.
        let r;
        try {
            r = renderFixture(ctx, dir, scenario);
        } catch (error) {
            const message = String(error?.message ?? error);
            const last = steps.at(-1);
            facts.stopped = { stage: `renderFixture[${scenario}]`, error: message };
            addCheck(ctx, `S3-install[${scenario}]`, "the harness from this tree installs into the fixture", "failed", [
                `FAIL the run STOPPED in renderFixture[${scenario}]: ${oneLine(error?.stack ?? message, 400)}`,
                `last recorded step: ${last?.label} — exit ${last?.exit} — ${oneLine(last?.outcome, 160)}`,
                "every required check of the fixed list not recorded was NOT RUN (neither proven nor failed); no container was started for this scenario.",
            ]);
            writeReceipt(ctx);
            say(`\nSTOPPED in renderFixture[${scenario}]: ${oneLine(message, 300)} — receipt: ${path.relative(REPO, path.join(ctx.runDir, "receipt.md"))}`);
            return 1;
        }
        // retention: its own host-side sequence (undeclare → dormant →
        // re-declare) and its own container run; no negative-control tamper.
        if (scenario === "retention") {
            assertRetention(ctx, dir, r, opts.barrierMs);
            continue;
        }
        if (scenario === "main") {
            facts.mainFixtureHead = r.fixtureHead;
            facts.mainCommits = r.commits;
        }
        let doctorAfter = { exit: r.doctor.exit, healthy: /result: HEALTHY/.test(r.doctor.stdout), fails: [], rosterLine: "", failLines: [] };
        if (scenario !== "main") {
            const note = applyVariant(ctx, scenario, r);
            const d = run(steps, `S5-doctor-after[${scenario}]`, HARNESS, ["doctor", "--target", r.fixture], { cwd: REPO, env: r.harnessEnv });
            doctorAfter = doctorSummary(d);
            say(`  tamper: ${note}\n  doctor after tamper: exit ${doctorAfter.exit}, FAIL: ${doctorAfter.fails.join(", ") || "(none)"}`);
        }
        const col = dockerCollect(ctx, dir, scenario, barrierMs, scenario === "main" ? 180000 : 120000);
        if (scenario === "main") {
            assertMain(ctx, col, r);
            const d = run(steps, "S4-doctor-post-run[main]", HARNESS, ["doctor", "--target", r.fixture], { cwd: REPO, env: r.harnessEnv });
            const post = doctorSummary(d);
            ctx.facts.doctorPostRun = post;
            // The container stages node_modules into .opencode/ and a lockfile
            // into the fenced HOME; neither is a managed file, so doctor must
            // stay healthy. Recorded as an observation (fixture plumbing).
            facts.observations.push(`doctor on the fixture AFTER the container run: exit ${post.exit}, ${post.healthy ? "HEALTHY" : "UNHEALTHY"}${post.fails.length ? `, FAIL: ${post.fails.join(", ")}` : ""}`);
            const fm = (col.collect && readJsonl(path.join(col.out, "mock-log.jsonl")).filter((q) => q.ev === "request" && q.klass === "leaf")) || [];
            const bySeat = {};
            for (const q of fm) {
                const s = (bySeat[q.seat] ??= { requests: 0, frontmatter: 0, chars: new Set() });
                s.requests += 1;
                if (q.system_starts_with_frontmatter) s.frontmatter += 1;
                s.chars.add(q.system_chars);
            }
            facts.frontmatterBySeat = Object.fromEntries(Object.entries(bySeat).map(([seat, s]) => [seat, { ...s, chars: [...s.chars] }]));
            facts.observations.push(frontmatterObservation(bySeat));
        } else if (scenario === "n1") assertN1(ctx, col, r, doctorAfter);
        else if (scenario === "n2") assertN2(ctx, col, r, doctorAfter);
    }

    // ── summary + receipt ──
    const skippedScenarios = SCENARIOS.filter((n) => !selected(n));
    for (const n of skippedScenarios) addCheck(ctx, `scenario-${n}`, `scenario ${n} was not selected (--only)`, "skipped", ["not run in this invocation"], "required");
    // The required set is FIXED (REQUIRED_CHECKS). Every expected id must be
    // present as a required check, nothing outside the list may be required,
    // and the count must equal the list — asserted here, never emergent.
    const expected = expectedRequiredIds(opts);
    const recordedRequired = ctx.checks.filter((c) => c.severity === "required");
    const recordedById = Object.fromEntries(recordedRequired.map((c) => [c.id, c]));
    // This coverage check is itself the last id of the list: it is being
    // recorded right now, so it is excluded from the "missing" comparison and
    // counted as the +1 in the count assertion.
    const expectedOthers = expected.filter((id) => id !== "S6-required-coverage");
    const missing = expectedOthers.filter((id) => !recordedById[id]);
    const extra = recordedRequired.filter((c) => !expected.includes(c.id) && !c.id.startsWith("scenario-")).map((c) => c.id);
    const nonScenario = recordedRequired.filter((c) => !c.id.startsWith("scenario-"));
    // The README's inventory is documentation OF this list; it must quote the
    // constant id by id (a renamed, added or moved id fails here until the
    // README is re-copied — the two cannot drift silently).
    const readme = readmeInventoryMatches();
    decide(ctx, "S6-required-coverage", `the required set is exactly the fixed list (${expected.length} id(s) for this selection), and README.md quotes that list`, [
        { ok: missing.length === 0, name: `every expected required check was recorded (${expected.length} id(s), this one last)`, detail: missing.length ? `MISSING: ${missing.join(", ")}` : expected.join(" ") },
        { ok: extra.length === 0, name: "no required check outside the fixed list", detail: extra.length ? `UNEXPECTED: ${extra.join(", ")}` : "(none)" },
        { ok: nonScenario.length + 1 === expected.length, name: `required count is exactly ${expected.length} (fixed list; this coverage check is the last of them)`, detail: `${nonScenario.length} recorded before this check + 1` },
        {
            ok: readme.same,
            name: 'the README inventory ("The required set is fixed") equals REQUIRED_CHECKS, id by id',
            detail: readme.same ? `${Object.values(readme.inv).reduce((n, g) => n + g.ids.length, 0)} id(s) in ${Object.keys(readme.inv).length} group(s)` : `README ${JSON.stringify(readme.inv)} vs driver ${JSON.stringify(REQUIRED_CHECKS)}`,
        },
    ]);
    const required = ctx.checks.filter((c) => c.severity === "required");
    const failed = required.filter((c) => c.status !== "proven");
    say(`\n== summary ==\n${required.length} required checks (fixed list: ${expected.length}; ${skippedScenarios.length} unselected scenario(s)); proven ${required.filter((c) => c.status === "proven").length}; not proven ${failed.length}${facts.build?.outcome === "reused" ? "; BINARY REUSED via --skip-build (no build ran)" : ""}`);
    for (const c of ctx.checks) say(`  ${c.status.toUpperCase().padEnd(18)} ${c.id}  ${c.name}`);
    const receipt = writeReceipt(ctx);
    say(`receipt: ${path.relative(REPO, receipt)}`);
    return failed.length ? 1 : 0;
}

if (process.argv[2] === "collect") {
    const scenario = process.argv[3] === "--scenario" ? process.argv[4] : process.argv[3];
    await containerCollect(scenario);
} else {
    const opts = parseArgs(process.argv.slice(2));
    if (opts.help) {
        process.stdout.write(
            [
                "review-roster canary — " + LABEL,
                "usage: node tests/e2e/review-roster-canary/run-e2e.mjs [--skip-build] [--only main,n1,n2,retention] [--barrier-ms N] [--rebuild-image]",
                `  env CANARY_RUNS_DIR=<dir>  relocate the run root (default ${path.relative(REPO, RUNS_ROOT)}; the runtime value is printed as "run directory" at start; must resolve inside the repo)`,
                "  host mode builds the image if needed, runs `make build` (required check S0-build: a",
                "  failed build stops the run before any fixture is rendered), renders the fixture,",
                "  runs the pinned OpenCode container with --network none, asserts O1-O7/N1-N2 (O5 compares the seats'",
                "  system prompts byte for byte; O6/O7 follow the generated leaf prompt through undeclare and",
                "  re-declare; N2's live-path refusal is SCRIPTED by the mock; N3 is recorded as",
                "  observation only) and",
                `  writes ${path.relative(REPO, RUNS_ROOT)}/<stamp>/receipt.md`,
                "  --skip-build  reuse the existing bin/vh-agent-harness: no build runs, the receipt says",
                "                REUSED, and S0-build is informational (the run is not bound to the tree)",
                "  --only <s>   debug a subset: the unselected scenarios are recorded as skipped, so the run always exits 1",
            ].join("\n") + "\n",
        );
        process.exit(0);
    }
    process.exit(await hostMain(opts));
}
