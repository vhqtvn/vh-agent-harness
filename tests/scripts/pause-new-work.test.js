// Black-box tests for the repo-scoped pause on NEW work (memo-4).
//
// These tests verify the behavioral crux: an ENGAGED sentinel refuses covered
// new-work admissions across all THREE covered seams (coord-task activation in
// state-lib.js, bgshell launch/resume, OpenCode TaskTool + dispatch commands)
// while an ABSENT sentinel permits them, and the fail-safe contract
// (malformed/unreadable -> engaged) holds.
//
// FIXTURE ISOLATION (load-bearing). No test reads or writes the operator's
// real .opencode/state, or any state root other than its own fixture:
//
//   - OPENCODE_STATE_ROOT is replaced at module load with a throwaway
//     directory, so a value inherited from the operator's environment can
//     never reach a real root, even on a code path that forgets to pin it.
//   - The TEMPLATE contract module and plugin are copied into a per-test
//     fixture tree and imported from there, so their repo-derived default
//     state root (<repo>/.opencode/state) is the fixture's, not the real
//     repo's. In-process writers always assert the resolved sentinel path is
//     inside the fixture first.
//   - state-lib.js (the rendered copy) is relocated into the fixture together
//     with its import closure, and every path-bearing env var is pinned to the
//     fixture, so bindings, cards and the coordinator-adoption marker it
//     writes all land inside the fixture.
//   - bgshell runs as a subprocess with a minimal environment: its repo-root
//     override is mandatory, its cwd is a fixture directory, and its session
//     lookup can never consult the operator's OpenCode database.
//   - These guards are shown REFUSING, not assumed from the happy path: see
//     "fixture isolation guards: negative controls" below.
//   - REPO is only ever READ (template sources, the rendered scripts tree to
//     relocate, command frontmatter). No test derives a state root from it.
//
// Run:  vh-agent-harness exec node --test tests/scripts/pause-new-work.test.js
//       (or: node --test tests/scripts/pause-new-work.test.js)

import { test } from "node:test";
import assert from "node:assert/strict";
import {
    chmodSync,
    copyFileSync,
    existsSync,
    lstatSync,
    mkdirSync,
    mkdtempSync,
    readdirSync,
    readFileSync,
    rmSync,
    symlinkSync,
    writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { basename, dirname, isAbsolute, join, relative, resolve } from "node:path";
import { spawnSync } from "node:child_process";
import { fileURLToPath, pathToFileURL } from "node:url";

const __dirname = dirname(fileURLToPath(import.meta.url));
const REPO = resolve(__dirname, "..", "..");
const TEMPLATE_SCRIPTS = join(REPO, "templates", "core", ".opencode", "scripts");
const TEMPLATE_PLUGINS = join(REPO, "templates", "core", ".opencode", "plugins");
const RENDERED_SCRIPTS = join(REPO, ".opencode", "scripts");
const COMMANDS_DIR = join(REPO, ".opencode", "commands");
const TEMPLATE_COMMANDS_DIR = join(REPO, "templates", "core", ".opencode", "commands");
const BGSHELL = join(REPO, "templates", "core", ".opencode", "skills", "bgshell-job", "scripts", "bgshell_job.py");

const SENTINEL_NAME = "pause-new-work.json";
const STATE_ROOT_ENV = "OPENCODE_STATE_ROOT";
const LOCAL_COORD_ROOT_ENV = "OPENCODE_LOCAL_COORDINATOR_ROOT";
const RUN_ROOT_ENV = "OPENCODE_RUN_ROOT";
const CLEARED_ASSUMPTIONS_ENV = "OPENCODE_CLEARED_ASSUMPTIONS_PATH";
const CWD_ENV = "OPENCODE_CWD";
const SESSION_ID_ENV = "OPENCODE_SESSION_ID";
// bgshell's env names carry the project-slug token in the template copy.
const BGSHELL_REPO_ROOT_ENV = "{{PROJECT_SLUG}}_BGSHELL_JOB_REPO_ROOT";
const BGSHELL_DB_ENV = "{{PROJECT_SLUG}}_BGSHELL_OPENCODE_DB";

const CHILD_PATH = process.env.PATH ?? "/usr/bin:/bin";
// The relative-import closure of the rendered state-lib.js.
const STATE_LIB_FILES = [
    "state-lib.js",
    "f3-design-readiness.js",
    "rewrite-parity-validate.js",
    "pause-new-work.js",
];
const FINAL_JOB_STATES = new Set(["succeeded", "failed", "stopped"]);
const BLOCKED_DISPATCH_COMMANDS = ["implement", "implement-goal", "research", "solution-brief", "deep-research"];
// The CURRENT `subtask: true` set, as documented (the /pause-new-work
// operating contract and the command doc list it together with the way to
// re-derive it). Each of these commands runs by spawning a child task, so
// while the pause is engaged it is admitted at the command seam and refused at
// the TaskTool seam. The set itself is read from the command frontmatter
// (subtaskCommands below); this pin only keeps the documented list and the real
// surface in step. When it fails, one of them moved: update both together.
const SUBTASK_COMMANDS_DOCUMENTED = [
    "adopt-plan",
    "approve-plan",
    "backlog-cleanup",
    "checkpoint-open",
    "commit-review",
    "docs-sync",
    "plans",
    "read-files",
    "repo-map",
    "session-name",
    "ship-review",
    "task-contract-open",
    "task-list",
    "workstream-open",
];

// FAIL-SAFE (module load): replace any OPENCODE_STATE_ROOT inherited from the
// operator's environment with a throwaway directory for the whole test process.
const FAILSAFE_STATE_ROOT = mkdtempSync(join(tmpdir(), "pause-nw-failsafe-"));
process.env[STATE_ROOT_ENV] = FAILSAFE_STATE_ROOT;
process.on("exit", () => rmSync(FAILSAFE_STATE_ROOT, { recursive: true, force: true }));

// === fixture helpers =========================================================

// fixture creates a temp dir removed when the test ends.
function fixture(t, label) {
    const dir = mkdtempSync(join(tmpdir(), `pause-nw-${label}-`));
    t.after(() => rmSync(dir, { recursive: true, force: true }));
    return dir;
}

// setEnvFor sets each var for the duration of the test (undefined deletes it)
// and restores the previous value afterwards.
function setEnvFor(t, vars) {
    const saved = {};
    for (const [name, value] of Object.entries(vars)) {
        saved[name] = process.env[name];
        if (value === undefined) delete process.env[name];
        else process.env[name] = value;
    }
    t.after(() => {
        for (const [name, value] of Object.entries(saved)) {
            if (value === undefined) delete process.env[name];
            else process.env[name] = value;
        }
    });
}

// assertInside fails unless p resolves inside root.
function assertInside(p, root, label = "path") {
    const rel = relative(resolve(root), resolve(p));
    assert.ok(
        rel !== "" && !rel.startsWith("..") && !isAbsolute(rel),
        `${label} ${p} must resolve inside the fixture ${root} (relative: ${rel})`,
    );
}

const sleep = (ms) => new Promise((resolve_) => setTimeout(resolve_, ms));

// permissionEnforced reports whether file modes can deny a read here. When
// they cannot (Windows, uid 0) the test is REPORTED SKIPPED, never passed.
function permissionEnforced(t) {
    if (process.platform === "win32") {
        t.skip("file modes do not deny reads on Windows");
        return false;
    }
    if (typeof process.getuid === "function" && process.getuid() === 0) {
        t.skip("permission-based degradation is not enforceable as root (uid 0 bypasses file modes)");
        return false;
    }
    return true;
}

// skipFailingExpectation records a KNOWN-BROKEN behaviour as a skipped test
// (reported skipped, never passed) and tells the caller not to run the body.
// Unlike Go's t.Skip, node's t.skip() does not abort execution, so the caller
// MUST return. The fix slice deletes the guard line to turn the body on.
function skipFailingExpectation(t, message) {
    t.skip(message);
    return true;
}

// skipOnWindows is the same guard for behaviours that need POSIX semantics.
function skipOnWindows(t, why) {
    if (process.platform !== "win32") return false;
    t.skip(why);
    return true;
}

function seedSentinel(sentinel, body) {
    mkdirSync(dirname(sentinel), { recursive: true });
    writeFileSync(sentinel, body);
}

// pauseRefusal matches the StateError the pause gate throws.
function pauseRefusal(detailPattern) {
    return (err) => {
        assert.equal(err.name, "StateError", `want a StateError, got ${err}`);
        assert.match(err.message, /Pause on new work is ENGAGED/);
        if (detailPattern) assert.match(err.message, detailPattern);
        return true;
    };
}

// notPauseRefusal matches any error that is NOT the pause gate.
function notPauseRefusal(err) {
    assert.doesNotMatch(String(err && err.message), /Pause on new work is ENGAGED/);
    return true;
}

// === contract module (template copy relocated into a fixture) ==============

// contractTree copies the TEMPLATE contract module into <fx>/.opencode/scripts.
// The module derives repoRoot() from __dirname, so inside the fixture its
// default state root is <fx>/.opencode/state.
function contractTree(t) {
    const fx = fixture(t, "contract");
    const scripts = join(fx, ".opencode", "scripts");
    mkdirSync(scripts, { recursive: true });
    copyFileSync(join(TEMPLATE_SCRIPTS, "pause-new-work.js"), join(scripts, "pause-new-work.js"));
    const url = pathToFileURL(join(scripts, "pause-new-work.js")).href;
    return { fx, url };
}

// contractHarness imports the relocated contract with OPENCODE_STATE_ROOT
// either deleted (module default root) or pinned to a subdirectory of the SAME
// fixture (passed by name, so an override can never point outside it).
async function contractHarness(t, { override } = {}) {
    const tree = contractTree(t);
    const overrideDir = override === undefined ? undefined : join(tree.fx, override);
    if (overrideDir !== undefined) assertInside(join(overrideDir, SENTINEL_NAME), tree.fx, "override sentinel");
    setEnvFor(t, { [STATE_ROOT_ENV]: overrideDir });
    const mod = await import(tree.url);
    const sentinel = mod.sentinelPath();
    assertInside(sentinel, tree.fx, "contract sentinel");
    return { ...tree, mod, sentinel };
}

// pluginHarness additionally relocates the TEMPLATE plugin, whose relative
// import then resolves to the relocated contract (one module instance).
async function pluginHarness(t, options) {
    const h = await contractHarness(t, options);
    const plugins = join(h.fx, ".opencode", "plugins");
    mkdirSync(plugins, { recursive: true });
    copyFileSync(join(TEMPLATE_PLUGINS, "pause-new-work.js"), join(plugins, "pause-new-work.js"));
    const { server } = await import(pathToFileURL(join(plugins, "pause-new-work.js")).href);
    const handlers = await server();
    return { ...h, handlers };
}

// probeContract runs a FRESH node process that imports the contract and
// performs one operation with only the given env and cwd. This is how the
// suite observes what a child process INHERITS, rather than what the test
// process sets on itself.
const CONTRACT_PROBE = [
    "const mod = await import(process.argv[1]);",
    "const op = process.argv[2];",
    'if (op === "path") {',
    '    console.log(JSON.stringify({ path: mod.sentinelPath(), state: mod.readPauseState() }));',
    '} else if (op === "engage") {',
    '    mod.engage(process.argv[3] || "");',
    '} else if (op === "disengage") {',
    "    mod.disengage();",
    '} else if (op === "engage-chdir-read") {',
    '    mod.engage(process.argv[3] || "");',
    "    process.chdir(process.argv[4]);",
    '    console.log(JSON.stringify({ path: mod.sentinelPath(), state: mod.readPauseState() }));',
    "} else {",
    '    throw new Error("unknown probe op: " + op);',
    "}",
].join("\n");

function probeEnv(override) {
    return { PATH: CHILD_PATH, [STATE_ROOT_ENV]: override };
}

function probeContract({ url, op, args = [], cwd, env }) {
    const r = spawnSync(process.execPath, ["--input-type=module", "-e", CONTRACT_PROBE, url, op, ...args], {
        cwd,
        env,
        encoding: "utf8",
        timeout: 20000,
    });
    assert.ifError(r.error);
    assert.equal(r.status, 0, `probe "${op}" must exit 0:\n${r.stdout}${r.stderr}`);
    return r.stdout.trim() ? JSON.parse(r.stdout) : null;
}

// === bgshell (Python port, subprocess seam) ==================================

function procState(pid) {
    try {
        const stat = readFileSync(`/proc/${pid}/stat`, "utf8");
        const close = stat.lastIndexOf(")");
        return stat.slice(close + 2, close + 3);
    } catch {
        return null;
    }
}

// isLive reports whether pid is a live (non-zombie) process whose command line
// still carries marker. Reading /proc avoids mistaking a recycled pid for a
// fixture process (and avoids signalling an unrelated one).
function isLive(pid, marker) {
    if (!Number.isInteger(pid) || pid <= 0) return false;
    if (process.platform !== "linux") {
        try {
            process.kill(pid, 0);
            return true;
        } catch {
            return false;
        }
    }
    const state = procState(pid);
    if (state === null || state === "Z") return false;
    let cmdline = null;
    try {
        cmdline = readFileSync(`/proc/${pid}/cmdline`, "utf8");
    } catch {
        // process exited between the two reads
    }
    return cmdline === null ? true : cmdline.includes(marker);
}

// killLeftover is the defensive cleanup: it only fires when a fixture process
// survived the test (bgshell starts wrapper and child in their own sessions,
// so the group signal reaches the whole process tree).
function killLeftover(pid, marker) {
    if (!isLive(pid, marker)) return;
    try {
        process.kill(-pid, "SIGKILL");
        return;
    } catch {
        // not a group leader (or already gone): fall through to the direct kill
    }
    try {
        process.kill(pid, "SIGKILL");
    } catch {
        // already gone
    }
}

// sandboxFixture is an isolated bgshell "repo": its root is passed explicitly
// through the repo-root override, so jobs, logs and the default sentinel all
// live under it.
function sandboxFixture(t) {
    const sb = fixture(t, "sandbox");
    const stateDir = join(sb, ".opencode", "state");
    mkdirSync(stateDir, { recursive: true });
    assert.equal(existsSync(join(stateDir, SENTINEL_NAME)), false, "a fresh sandbox must be disengaged");
    return { sb, stateDir, sentinel: join(stateDir, SENTINEL_NAME) };
}

// runBgshell runs one bgshell verb with a MINIMAL environment.
function runBgshell(args, { sandbox, stateRoot, cwd = sandbox }) {
    // Hard precondition: without the repo-root override bgshell would resolve
    // its repo root from its own file location — the real source tree.
    assert.ok(sandbox, "bgshell must be given an isolated repo-root sandbox");
    assert.ok(stateRoot !== undefined, "bgshell must be given an explicit OPENCODE_STATE_ROOT");
    const env = {
        PATH: CHILD_PATH,
        PYTHONIOENCODING: "utf-8",
        PYTHONUTF8: "1",
        // Isolation pins. They come last so nothing can override them.
        [BGSHELL_REPO_ROOT_ENV]: sandbox,
        [STATE_ROOT_ENV]: stateRoot,
        // A nonexistent fixture path: the session lookup never reads the
        // operator's OpenCode database.
        [BGSHELL_DB_ENV]: join(sandbox, "no-opencode.db"),
        [SESSION_ID_ENV]: "pause-nw-session",
    };
    return spawnSync("python3", [BGSHELL, ...args], { cwd, env, encoding: "utf8", timeout: 30000 });
}

function refusalText(r) {
    return `${r.stdout || ""}${r.stderr || ""}`;
}

function seedFinishedJob(sandbox, { session = "s", job = "j", command = ["true"] } = {}) {
    const jobDir = join(sandbox, "tmp", "agent-runs", session, "bg-jobs", job);
    const stamp = "2026-01-01T00:00:00Z";
    mkdirSync(jobDir, { recursive: true });
    const jobFile = join(jobDir, "job.json");
    writeFileSync(
        jobFile,
        JSON.stringify(
            {
                schema_version: 1,
                session_name: session,
                job_name: job,
                state: "succeeded",
                attempt: 1,
                cwd: sandbox,
                command,
                env_overrides: {},
                job_dir: relative(sandbox, jobDir),
                log_path: relative(sandbox, join(jobDir, "job.log")),
                created_at: stamp,
                updated_at: stamp,
                wrapper_pid: null,
                child_pid: null,
                child_pgid: null,
                return_code: 0,
                started_at: stamp,
                finished_at: stamp,
                interrupted_at: null,
                stop_requested_at: null,
            },
            null,
            2,
        ) + "\n",
    );
    return jobFile;
}

// settleJob polls the job file until the job reaches a final state AND its
// wrapper and child are no longer live. It reports what it observed; the
// caller asserts, so a survivor is a FAILURE, not something quietly killed.
async function settleJob(jobFile, { wrapperMarker, childMarker, timeoutMs = 15000 }) {
    const deadline = Date.now() + timeoutMs;
    for (;;) {
        const job = JSON.parse(readFileSync(jobFile, "utf8"));
        const wrapperLive = isLive(job.wrapper_pid, wrapperMarker);
        const childLive = isLive(job.child_pid, childMarker);
        if (FINAL_JOB_STATES.has(job.state) && !wrapperLive && !childLive) return { job, settled: true };
        if (Date.now() >= deadline) return { job, settled: false };
        await sleep(25);
    }
}

// spawnAndSettle runs one REAL bgshell launch (or resume of a seeded job),
// waits for it to finish, and returns what was observed. The child command is
// short-lived by construction, so a failed assertion can never leave a
// long-running process behind even if the cleanup misses.
async function spawnAndSettle(t, { verb, sandbox, stateRoot, cwd = sandbox, session = "s", job = "j" }) {
    const token = `pause-nw-${process.pid}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`;
    const script = `sleep 1.5; printf ran > child-ran.txt # ${token}`;
    const jobDir = join(sandbox, "tmp", "agent-runs", session, "bg-jobs", job);
    const jobFile = join(jobDir, "job.json");
    let args;
    if (verb === "launch") {
        args = ["launch", "--session", session, "--job", job, "--", "sh", "-c", script];
    } else {
        seedFinishedJob(sandbox, { session, job, command: ["sh", "-c", script] });
        args = ["resume", "--session", session, "--job", job];
    }
    const r = runBgshell(args, { sandbox, stateRoot, cwd });
    const out = refusalText(r);
    assert.ifError(r.error);
    assert.equal(r.status, 0, `${verb} must exit 0 when the pause is off:\n${out}`);
    const status = JSON.parse(r.stdout);
    assert.ok(Number.isInteger(status.wrapper_pid) && status.wrapper_pid > 0, `${verb} must report a spawned wrapper pid:\n${out}`);
    if (verb === "launch") assert.ok(existsSync(jobFile), "a permitted launch must write the job file");
    assert.equal(status.job_dir, relative(sandbox, jobDir), "the job must live under the sandbox repo root");
    // pid -> the marker its command line must still carry to count as ours.
    const tracked = new Map();
    const track = (pid, marker) => {
        if (Number.isInteger(pid) && pid > 0) tracked.set(pid, marker);
    };
    track(status.wrapper_pid, jobDir);
    track(status.child_pid, token);
    try {
        const observed = await settleJob(jobFile, { wrapperMarker: jobDir, childMarker: token });
        track(observed.job.wrapper_pid, jobDir);
        track(observed.job.child_pid, token);
        return { status, ...observed, jobDir, jobFile, token, out };
    } finally {
        for (const [pid, marker] of tracked) killLeftover(pid, marker);
    }
}

// assertCleanSpawn is the strengthened "launch really happened" proof.
//
// The state in the LAUNCH SNAPSHOT is not load-bearing. The child lives 1.5 s,
// and the snapshot is whatever the job file held when the launcher re-read it,
// so under load the wrapper can already report "succeeded" by then. Demanding
// "starting" or "running" there made this proof depend on catching a 1.5 s
// window, which is a timing flake, not a defect signal. What IS load-bearing is
// everything observed afterwards: a refused launch never gets here (spawnAndSettle
// asserts exit 0, a wrapper pid and the job file first), and the settled job
// record below must show the child really ran to completion inside the sandbox.
function assertCleanSpawn(spawned, sandbox, verb) {
    assert.ok(
        ["starting", "running", "succeeded"].includes(spawned.status.state),
        `${verb} must report a job the wrapper started, got ${spawned.status.state}: ${JSON.stringify(spawned.status)}`,
    );
    assert.equal(
        spawned.settled,
        true,
        `${verb}: wrapper and child must both exit (wrapper_pid=${spawned.job.wrapper_pid} child_pid=${spawned.job.child_pid} state=${spawned.job.state})`,
    );
    assert.ok(Number.isInteger(spawned.job.child_pid) && spawned.job.child_pid > 0, `${verb} must record a real child pid`);
    assert.equal(spawned.job.state, "succeeded", `final job record: ${JSON.stringify(spawned.job)}`);
    assert.equal(spawned.job.return_code, 0);
    assert.ok(spawned.job.started_at && spawned.job.finished_at, `${verb} must record start and finish times`);
    // The child really ran, and it ran INSIDE the sandbox.
    assert.equal(readFileSync(join(sandbox, "child-ran.txt"), "utf8"), "ran", "the child must have executed in the sandbox cwd");
}

// === fixture isolation guards: negative controls ============================
//
// The guards that keep a paused fixture away from the operator's real state
// (assertInside, the override check in contractHarness, and the two
// preconditions in runBgshell) all sit on the happy path, where they never
// fire. These controls REMOVE the isolation and show each guard refusing. A
// guard that has never been seen refusing might be dead code, and every
// isolation claim in this file rests on these.
//
// Each control stays safe if its guard were broken: the one without a
// repo-root sandbox passes only read-only arguments, so a regression there
// cannot write into the real source tree.

test("isolation guard (negative control): assertInside refuses every escape from the fixture root", (t) => {
    const fx = fixture(t, "guard");
    const root = join(fx, "root");
    const inside = join(root, "inside", "deep");
    // A sibling whose name merely STARTS with the root's own name: the trap a
    // string-prefix check falls into and a path-relative check does not.
    const prefixSibling = join(fx, "root-sibling");
    mkdirSync(inside, { recursive: true });
    mkdirSync(prefixSibling, { recursive: true });

    const refuse = (p, label = "path") =>
        assert.throws(
            () => assertInside(p, root, label),
            (err) => {
                assert.equal(err.code, "ERR_ASSERTION", `want the guard's own assertion, got ${err}`);
                assert.match(err.message, new RegExp(`^${label} `), "the refusal must name the guarded path");
                assert.match(err.message, /must resolve inside the fixture/);
                return true;
            },
            `${p} escapes ${root} and must be refused`,
        );

    // Control for the control: a path inside is accepted, so the refusals below
    // come from the escape, not from a guard that always throws.
    assert.doesNotThrow(() => assertInside(join(inside, "a.json"), root));

    refuse(join(root, "..", "escape.json")); // the parent directory
    refuse(join(inside, "..", "..", "..", "escape.json")); // climbing out from below
    refuse(root, "root itself"); // the root is not inside itself
    refuse(join(prefixSibling, SENTINEL_NAME), "prefix sibling"); // "root-sibling" is not under "root"
    refuse(join(fx, "elsewhere", "a.json")); // outside the root, still inside the fixture
});

test("isolation guard (negative control): contractHarness refuses an override that escapes the fixture, before any env is set", async (t) => {
    const inherited = process.env[STATE_ROOT_ENV];
    const escapes = ["../escape", "nested/../../escape", "..", "../pause-nw-contract-escape/x"];
    for (const override of escapes) {
        await assert.rejects(
            () => contractHarness(t, { override }),
            (err) => {
                assert.equal(err.code, "ERR_ASSERTION", `want the guard's own assertion, got ${err}`);
                assert.match(err.message, /override sentinel .* must resolve inside the fixture/);
                return true;
            },
            `override ${JSON.stringify(override)} escapes the fixture and must be refused`,
        );
    }
    // The guard runs BEFORE setEnvFor(): a refusal leaves the variable exactly
    // as the surrounding process had it instead of pointing it at the escape.
    assert.equal(process.env[STATE_ROOT_ENV], inherited);
});

test("isolation guard (negative control): runBgshell refuses to spawn without an isolated repo-root sandbox", (t) => {
    // Without the repo-root override bgshell would resolve its repo root from
    // its own file location: the real source tree. So this control passes ONLY
    // read-only arguments; if the guard were broken nothing would be written.
    const a = sandboxFixture(t);
    assert.throws(
        () => runBgshell(["--help"], { stateRoot: a.stateDir }),
        (err) => {
            assert.equal(err.code, "ERR_ASSERTION", `want the guard's own assertion, got ${err}`);
            assert.match(err.message, /bgshell must be given an isolated repo-root sandbox/);
            return true;
        },
    );
    // Control for the control: the same read-only call is allowed once the
    // isolation is present, so the refusal above is about the missing sandbox.
    const b = sandboxFixture(t);
    const allowed = runBgshell(["--help"], { sandbox: b.sb, stateRoot: b.stateDir });
    assert.ifError(allowed.error);
    assert.doesNotMatch(refusalText(allowed), /bgshell must be given/);
});

test("isolation guard (negative control): runBgshell refuses to spawn without an explicit OPENCODE_STATE_ROOT, and nothing is launched", (t) => {
    const { sb } = sandboxFixture(t);
    // The same trace command the real-launch proofs use: if the guard were
    // broken this launch would leave a job dir and child-ran.txt in the sandbox.
    assert.throws(
        () =>
            runBgshell(["launch", "--session", "s", "--job", "j", "--", "sh", "-c", "sleep 1.5; printf ran > child-ran.txt"], {
                sandbox: sb,
            }),
        (err) => {
            assert.equal(err.code, "ERR_ASSERTION", `want the guard's own assertion, got ${err}`);
            assert.match(err.message, /bgshell must be given an explicit OPENCODE_STATE_ROOT/);
            return true;
        },
    );
    assert.equal(existsSync(join(sb, "tmp", "agent-runs", "s", "bg-jobs", "j")), false, "the refusal must precede the job write");
    assert.equal(existsSync(join(sb, "child-ran.txt")), false, "the refusal must precede any child");
});

// === state-lib activation gate (seam #1) ====================================
//
// The rendered state-lib.js is exercised from a copy relocated into the
// fixture together with its import closure. Its repoRoot() derives from
// __dirname, so the state root, the coordinator registry, the session bindings
// and the coordinator-adoption marker it writes all land inside the fixture.

async function stateLibWorld(t) {
    const fx = fixture(t, "statelib");
    const scripts = join(fx, ".opencode", "scripts");
    mkdirSync(scripts, { recursive: true });
    for (const name of STATE_LIB_FILES) copyFileSync(join(RENDERED_SCRIPTS, name), join(scripts, name));
    const coordRoot = join(fx, ".local", "coordinator");
    setEnvFor(t, {
        [STATE_ROOT_ENV]: join(fx, ".opencode", "state"),
        [LOCAL_COORD_ROOT_ENV]: coordRoot,
        [RUN_ROOT_ENV]: join(fx, "tmp", "agent-runs"),
        [CLEARED_ASSUMPTIONS_ENV]: join(fx, ".local", "cleared-assumptions.yaml"),
        [CWD_ENV]: fx,
        [SESSION_ID_ENV]: undefined,
    });
    const lib = await import(pathToFileURL(join(scripts, "state-lib.js")).href);
    assert.equal(lib.repoRoot(), fx, "the relocated state-lib must treat the fixture as its repo root");
    // state-lib imports its pause contract from the SAME relocated tree, so
    // this is the very module instance the gate consults.
    const contract = await import(pathToFileURL(join(scripts, "pause-new-work.js")).href);
    const sentinel = contract.sentinelPath();
    assertInside(sentinel, fx, "state-lib fixture sentinel");
    const tasksDir = join(coordRoot, "tasks");
    mkdirSync(tasksDir, { recursive: true });
    const writeCard = (taskId, fields) => {
        const path = join(tasksDir, `${taskId}.json`);
        writeFileSync(
            path,
            JSON.stringify(
                {
                    title: "Pause fixture task",
                    task_type: "implementation",
                    coordination_mode: "short",
                    primary_lane: "build",
                    task_id: taskId,
                    status: "ready",
                    files_in_scope: ["internal/cli/pause_new_work_test.go"],
                    success_criteria: ["the fixture behaviour is characterized"],
                    validation_plan: ["node --test tests/scripts/pause-new-work.test.js"],
                    ...fields,
                },
                null,
                2,
            ) + "\n",
        );
        return path;
    };
    return {
        fx,
        lib,
        contract,
        sentinel,
        writeCard,
        engage: (reason) => contract.engage(reason),
        disengage: () => contract.disengage(),
        bind: (sessionId, alias) => lib.bindSessionName(sessionId, alias, { cwd: fx }),
    };
}

const readCard = (path) => JSON.parse(readFileSync(path, "utf8"));
const lastEvent = (card) => card.history[card.history.length - 1].event;

// A working card with an unambiguous owner: in-flight under every rule.
const OWNED_WORKING = {
    status: "working",
    session_aliases: ["owner-a"],
    active_session_alias: "owner-a",
    claimed_at: "2026-11-25T09:00:00Z",
};

// === contract ===============================================================

test("contract: absent sentinel -> disengaged at the module default root (inside the fixture)", async (t) => {
    const { fx, mod, sentinel } = await contractHarness(t);
    assert.equal(mod.repoRoot(), fx);
    assert.equal(sentinel, join(fx, ".opencode", "state", SENTINEL_NAME));
    const s = mod.readPauseState();
    assert.equal(s.engaged, false);
    assert.equal(s.degraded, false);
    assert.equal(s.meta, null);
    assert.equal(mod.status().engaged, false);
    assert.equal(mod.status().path, sentinel);
});

test("contract: absent sentinel -> disengaged at an override root (inside the fixture)", async (t) => {
    const { fx, mod, sentinel } = await contractHarness(t, { override: "override-state" });
    assert.equal(sentinel, join(fx, "override-state", SENTINEL_NAME));
    assert.equal(mod.readPauseState().engaged, false);
});

test("contract: present + valid -> engaged, not degraded", async (t) => {
    const { mod, sentinel } = await contractHarness(t);
    seedSentinel(sentinel, JSON.stringify({ engaged_at: "2026-08-10T00:00:00Z", reason: "x" }));
    const s = mod.readPauseState();
    assert.equal(s.engaged, true);
    assert.equal(s.degraded, false);
    assert.equal(s.meta && s.meta.reason, "x");
});

test("contract: present + malformed JSON -> engaged (fail-safe), not degraded", async (t) => {
    const { mod, sentinel } = await contractHarness(t);
    seedSentinel(sentinel, "{not valid json");
    const s = mod.readPauseState();
    assert.equal(s.engaged, true, "malformed content must be engaged (fail-safe)");
    assert.equal(s.degraded, false, "malformed content is advisory, not a degraded FS failure");
    assert.equal(s.meta, null);
});

test("contract: present + empty body -> engaged (fail-safe), not degraded", async (t) => {
    const { mod, sentinel } = await contractHarness(t);
    seedSentinel(sentinel, "   \n");
    const s = mod.readPauseState();
    assert.equal(s.engaged, true);
    assert.equal(s.degraded, false);
});

test("contract: unreadable (perm denied) -> engaged + degraded", async (t) => {
    if (!permissionEnforced(t)) return;
    const { mod, sentinel } = await contractHarness(t);
    seedSentinel(sentinel, JSON.stringify({ reason: "x" }));
    chmodSync(sentinel, 0o000);
    try {
        const s = mod.readPauseState();
        assert.equal(s.engaged, true, "unreadable sentinel must be engaged (fail-safe)");
        assert.equal(s.degraded, true, "unreadable sentinel must report degraded");
        assert.match(String(s.error), /EACCES/);
        assert.match(mod.formatRefusal("probe"), /\(DEGRADED:/);
    } finally {
        chmodSync(sentinel, 0o644); // restore so the fixture cleanup can delete it
    }
});

// A directory is a deterministic degraded read (no permission dependence).
test("contract: directory at the sentinel path -> engaged + degraded (EISDIR)", async (t) => {
    const { mod, sentinel } = await contractHarness(t);
    mkdirSync(sentinel, { recursive: true });
    const s = mod.readPauseState();
    assert.equal(s.engaged, true, "a directory sentinel must be engaged (fail-safe)");
    assert.equal(s.degraded, true, "a directory sentinel is an indeterminate read: degraded");
    assert.equal(s.meta, null);
    assert.match(String(s.error), /EISDIR/);
    assert.match(mod.formatRefusal("probe"), /\(DEGRADED:/);
});

test("contract: engage writes sentinel, disengage removes it, status reports", async (t) => {
    const { mod, sentinel } = await contractHarness(t);
    assert.equal(mod.readPauseState().engaged, false);
    const e = mod.engage("  maintenance window  ");
    assert.equal(e.engaged, true);
    assert.equal(e.path, sentinel);
    assert.match(
        String(e.meta.engaged_at),
        /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$/,
        "the JS writer emits millisecond precision",
    );
    assert.equal(e.meta.reason, "maintenance window", "the reason is trimmed");
    assert.ok(existsSync(sentinel));
    assert.equal(JSON.parse(readFileSync(sentinel, "utf8")).reason, "maintenance window");
    assert.equal(mod.readPauseState().engaged, true);
    const st = mod.status();
    assert.equal(st.engaged, true);
    assert.equal(st.path, sentinel);
    // Re-engaging overwrites: last writer wins.
    mod.engage("second");
    assert.equal(mod.readPauseState().meta.reason, "second");
    const d = mod.disengage();
    assert.equal(d.engaged, false);
    assert.equal(d.existed, true);
    assert.equal(d.path, sentinel);
    assert.equal(existsSync(sentinel), false);
    assert.equal(mod.readPauseState().engaged, false);
});

test("contract: directory at the sentinel path -> engage and disengage both refuse and leave it in place", async (t) => {
    const { mod, sentinel } = await contractHarness(t);
    mkdirSync(sentinel, { recursive: true });
    assert.throws(() => mod.engage("x"), (err) => err.code === "EISDIR");
    assert.throws(() => mod.disengage(), (err) => err.code === "EISDIR");
    assert.ok(lstatSync(sentinel).isDirectory(), "refused writers must leave the directory in place");
    assert.equal(mod.readPauseState().degraded, true, "the pause stays engaged + degraded");
});

test("contract: formatRefusal mentions the bounded scope (NOT global)", async (t) => {
    const { mod } = await contractHarness(t);
    mod.engage("x");
    const msg = mod.formatRefusal("task activation");
    assert.match(msg, /ENGAGED/);
    assert.match(msg, /task activation/);
    assert.match(msg, /repo-scoped pause on NEW work/);
    assert.match(msg, /In-flight work is NOT affected/);
    // naming honesty: must NOT claim global pause
    assert.doesNotMatch(msg, /global pause|ESTOP|abort|kill switch/i, "formatRefusal must not claim global pause");
});

// The Go writer emits whole seconds (RFC3339), the JS writer milliseconds.
// Both are advisory and must surface verbatim.
test("contract: formatRefusal surfaces engaged_at and reason verbatim for both writer precisions", async (t) => {
    const { mod, sentinel } = await contractHarness(t);
    seedSentinel(sentinel, JSON.stringify({ engaged_at: "2026-11-25T09:00:00Z", reason: "written by the Go verb" }));
    let msg = mod.formatRefusal("probe");
    assert.match(msg, /Pause on new work is ENGAGED at 2026-11-25T09:00:00Z\./);
    assert.match(msg, /\n  reason: written by the Go verb\n/);
    seedSentinel(sentinel, JSON.stringify({ engaged_at: "2026-11-25T09:00:00.123Z", reason: "written by the JS contract" }));
    msg = mod.formatRefusal("probe");
    assert.match(msg, /ENGAGED at 2026-11-25T09:00:00\.123Z\./);
    assert.match(msg, /\n  reason: written by the JS contract\n/);
});

test("contract: dispatch blocklist covers the new-work set, excludes write-task and resume-task", async (t) => {
    const { mod } = await contractHarness(t);
    const { isBlockedDispatchCommand, PAUSE_BLOCKED_DISPATCH_COMMANDS } = mod;
    // covered new-work dispatch commands (the "begin new delegated work" class)
    for (const c of BLOCKED_DISPATCH_COMMANDS) {
        assert.equal(isBlockedDispatchCommand(c), true, `${c} should be blocked`);
        assert.equal(isBlockedDispatchCommand("/" + c), true, `/${c} should be blocked`);
    }
    assert.deepEqual([...PAUSE_BLOCKED_DISPATCH_COMMANDS].sort(), [...BLOCKED_DISPATCH_COMMANDS].sort());
    // exact, case-sensitive NAMES only: no prefix, substring or case folding
    for (const c of ["implementation", "researcher", "IMPLEMENT", ""]) {
        assert.equal(isBlockedDispatchCommand(c), false, `"${c}" must not match the blocklist`);
    }
    assert.equal(isBlockedDispatchCommand(null), false, "a non-string never matches");
    // write-task MUST stay available (creates candidate transport, not execution)
    assert.equal(isBlockedDispatchCommand("write-task"), false, "write-task must NOT be blocked");
    // resume-task is NOT command-level blocked: it is BOTH a new-dispatch AND a
    // continuation entry point; the precise ready->working gate is in JS
    // activateCoordinationTask. Blanket-blocking would forbid continuation.
    assert.equal(isBlockedDispatchCommand("resume-task"), false, "resume-task must NOT be command-blocked");
    for (const c of ["task-list", "task-closeout", "status", "session-start", "coordination"]) {
        assert.equal(isBlockedDispatchCommand(c), false, `${c} must NOT be command-blocked`);
    }
});

// Fiction guard (defer-017 open question, decided 2026-11-15: ADD): every
// blocklist entry must exist as a command in the LIVE rendered dispatch
// surface (.opencode/commands/ — templates/core commands union the selected
// overlay packs, kept in sync by make update). This is deliberately NOT a
// templates/core-only check: deep-research ships via the
// native-deep-research-pilot overlay pack, and a core-only guard would
// misclassify it as fiction. The guard fails when (a) a blocklist entry
// references a command that no longer exists anywhere in the rendered
// surface, or (b) the rendered tree is stale relative to the contract
// (make update not run).
test("fiction guard: every blocklist entry exists in the rendered command surface", async (t) => {
    const { mod } = await contractHarness(t);
    const { PAUSE_BLOCKED_DISPATCH_COMMANDS } = mod;
    assert.ok(PAUSE_BLOCKED_DISPATCH_COMMANDS.length > 0, "blocklist must not be empty");
    for (const c of PAUSE_BLOCKED_DISPATCH_COMMANDS) {
        assert.ok(
            existsSync(join(COMMANDS_DIR, `${c}.md`)),
            `blocklist entry "${c}" has no command file in the rendered dispatch surface ` +
                `(.opencode/commands/${c}.md). Either the command was removed (update the ` +
                `blocklist) or the rendered tree is stale (run make update).`,
        );
    }
});

// === OPENCODE_STATE_ROOT override semantics ==================================

test("override: OPENCODE_STATE_ROOT is trimmed, whitespace-only falls back to the module default, and is read at call time", async (t) => {
    const { fx, mod } = await contractHarness(t);
    const padded = join(fx, "padded-state");
    assertInside(join(padded, SENTINEL_NAME), fx, "padded override sentinel");
    process.env[STATE_ROOT_ENV] = `  ${padded}  `;
    assert.equal(mod.sentinelPath(), join(padded, SENTINEL_NAME), "a padded override is trimmed");
    process.env[STATE_ROOT_ENV] = " \t\n";
    assert.equal(
        mod.sentinelPath(),
        join(fx, ".opencode", "state", SENTINEL_NAME),
        "a whitespace-only override is not an override",
    );
    // The module was imported before every change above: the env is consulted
    // per call, not captured at import.
    const second = join(fx, "second-state");
    assertInside(join(second, SENTINEL_NAME), fx, "second override sentinel");
    process.env[STATE_ROOT_ENV] = second;
    assert.equal(mod.sentinelPath(), join(second, SENTINEL_NAME), "the env is read at call time");
});

test("override: an absolute OPENCODE_STATE_ROOT inherited from the parent process wins over the module default", async (t) => {
    const { fx, url } = contractTree(t);
    const override = join(fx, "inherited-state");
    const sentinel = join(override, SENTINEL_NAME);
    assertInside(sentinel, fx, "inherited override sentinel");
    // The child process receives the override only through its environment.
    probeContract({ url, op: "engage", args: ["maintenance"], cwd: fx, env: probeEnv(override) });
    assert.equal(existsSync(sentinel), true, "the child must write through the inherited override");
    assert.equal(existsSync(join(fx, ".opencode", "state", SENTINEL_NAME)), false, "the module default root stays untouched");
    const viaOverride = probeContract({ url, op: "path", cwd: fx, env: probeEnv(override) });
    assert.equal(viaOverride.path, sentinel);
    assert.equal(viaOverride.state.engaged, true);
    // A sibling child WITHOUT the override reads the module default: disengaged.
    const viaDefault = probeContract({ url, op: "path", cwd: fx, env: probeEnv(undefined) });
    assert.equal(viaDefault.path, join(fx, ".opencode", "state", SENTINEL_NAME));
    assert.equal(viaDefault.state.engaged, false);
});

// A relative override is resolved against the process cwd, in every process
// that reads it: with the SAME cwd the node contract and the Python port name
// the SAME destination; from another cwd the same relative name resolves
// elsewhere. (The Go verb resolves it the same way — see
// TestPauseOverride_RelativeFollowsProcessCwd.)
test("override: a relative OPENCODE_STATE_ROOT resolves against the process cwd (node contract and python bgshell agree)", async (t) => {
    const { fx, url } = contractTree(t);
    const work = join(fx, "work");
    const elsewhere = join(fx, "elsewhere");
    mkdirSync(work, { recursive: true });
    mkdirSync(elsewhere, { recursive: true });
    const sentinel = join(work, "rel-state", SENTINEL_NAME);
    assertInside(sentinel, fx, "relative override sentinel");

    probeContract({ url, op: "engage", args: ["maintenance"], cwd: work, env: probeEnv("rel-state") });
    assert.equal(existsSync(sentinel), true, "node: the relative override resolves against the cwd");
    const fromWork = probeContract({ url, op: "path", cwd: work, env: probeEnv("rel-state") });
    assert.equal(fromWork.state.engaged, true);

    // python, same cwd: same destination -> engaged -> refused
    const refused = runBgshell(["launch", "--session", "s", "--job", "j", "--", "sh", "-c", "sleep 30"], {
        sandbox: fx,
        stateRoot: "rel-state",
        cwd: work,
    });
    assert.notEqual(refused.status, 0, "python must see the sentinel the node child wrote");
    assert.match(refusalText(refused), /Pause on new work is ENGAGED/);

    // python, another cwd: the relative name resolves elsewhere (absent) -> permitted
    const spawned = await spawnAndSettle(t, { verb: "launch", sandbox: fx, stateRoot: "rel-state", cwd: elsewhere });
    assertCleanSpawn(spawned, fx, "launch");
    assert.equal(existsSync(join(elsewhere, "rel-state", SENTINEL_NAME)), false, "an absent sentinel is never created by a launch");
    const fromElsewhere = probeContract({ url, op: "path", cwd: elsewhere, env: probeEnv("rel-state") });
    assert.equal(fromElsewhere.state.engaged, false);
});

// === symlink semantics (characterization for the slice-3 writer hardening) ===

async function symlinkFixture(t, { targetBody }) {
    const h = await contractHarness(t);
    const targetDir = join(h.fx, "elsewhere");
    mkdirSync(targetDir, { recursive: true });
    const target = join(targetDir, "target.json");
    if (targetBody !== undefined) writeFileSync(target, targetBody);
    mkdirSync(dirname(h.sentinel), { recursive: true });
    symlinkSync(target, h.sentinel);
    return { ...h, target };
}

test("contract: symlink to a regular file -> engaged; disengage removes the link only", async (t) => {
    if (skipOnWindows(t, "creating symbolic links needs extra privileges on Windows")) return;
    const body = JSON.stringify({ engaged_at: "2026-08-10T00:00:00Z", reason: "via link" });
    const { mod, sentinel, target } = await symlinkFixture(t, { targetBody: body });
    // Read follows the link.
    const s = mod.readPauseState();
    assert.equal(s.engaged, true);
    assert.equal(s.degraded, false);
    assert.equal(s.meta && s.meta.reason, "via link");
    // Disengage removes the link itself; the target is untouched.
    const d = mod.disengage();
    assert.equal(d.existed, true);
    assert.equal(lstatExists(sentinel), false, "the sentinel link must be gone");
    assert.equal(readFileSync(target, "utf8"), body, "the link target must survive disengage");
    assert.equal(mod.readPauseState().engaged, false);
});

test("contract: dangling symlink -> disengaged (existence is the authority)", async (t) => {
    if (skipOnWindows(t, "creating symbolic links needs extra privileges on Windows")) return;
    const { mod, sentinel, target } = await symlinkFixture(t, {});
    const s = mod.readPauseState();
    assert.equal(s.engaged, false);
    assert.equal(s.degraded, false);
    // Disengage removes the link itself and never materialises the target.
    const d = mod.disengage();
    assert.equal(d.existed, true);
    assert.equal(lstatExists(sentinel), false, "the dangling link must be gone");
    assert.equal(existsSync(target), false, "the missing target must not be created");
});

test("contract: engage through a dangling symlink creates the target", async (t) => {
    if (skipOnWindows(t, "creating symbolic links needs extra privileges on Windows")) return;
    const { mod, sentinel, target } = await symlinkFixture(t, {});
    const e = mod.engage("maintenance");
    assert.equal(e.path, sentinel);
    assert.equal(lstatSync(sentinel).isSymbolicLink(), true, "the link stays a link");
    assert.equal(JSON.parse(readFileSync(target, "utf8")).reason, "maintenance", "the sentinel is written at the target");
    const s = mod.readPauseState();
    assert.equal(s.engaged, true);
    assert.equal(s.degraded, false);
});

test("contract: engage through a symlink overwrites the target", async (t) => {
    if (skipOnWindows(t, "creating symbolic links needs extra privileges on Windows")) return;
    const { mod, sentinel, target } = await symlinkFixture(t, {
        targetBody: JSON.stringify({ engaged_at: "2026-08-10T00:00:00Z", reason: "original" }),
    });
    mod.engage("replacement");
    assert.equal(lstatSync(sentinel).isSymbolicLink(), true, "the link stays a link");
    assert.equal(JSON.parse(readFileSync(target, "utf8")).reason, "replacement", "the target is overwritten in place");
});

function lstatExists(p) {
    try {
        lstatSync(p);
        return true;
    } catch {
        return false;
    }
}

// === plugin contract (logic-level; OpenCode not spun up) ===================

test("plugin: TaskTool blocked when engaged, other tools pass", async (t) => {
    const { fx, mod, handlers, sentinel } = await pluginHarness(t);
    assertInside(sentinel, fx, "plugin fixture sentinel");
    mod.engage("x");
    // TaskTool when engaged -> throws
    await assert.rejects(
        () => handlers["tool.execute.before"]({ tool: "task", sessionID: "s", callID: "c" }, { args: {} }),
        (err) => {
            assert.match(err.message, /Pause on new work is ENGAGED/);
            assert.match(err.message, /TaskTool dispatch/);
            return true;
        },
    );
    // other tools when engaged -> pass (no throw)
    for (const tool of ["read", "bash", "write", "glob", "grep", "edit"]) {
        await handlers["tool.execute.before"]({ tool, sessionID: "s", callID: "c" }, { args: {} });
    }
});

test("plugin: TaskTool permitted when disengaged", async (t) => {
    const { handlers } = await pluginHarness(t);
    await handlers["tool.execute.before"]({ tool: "task", sessionID: "s", callID: "c" }, { args: {} });
});

test("plugin: degraded sentinel (directory) -> TaskTool and dispatch commands refused with the DEGRADED note", async (t) => {
    const { mod, handlers, sentinel } = await pluginHarness(t);
    mkdirSync(sentinel, { recursive: true });
    await assert.rejects(
        () => handlers["tool.execute.before"]({ tool: "task", sessionID: "s", callID: "c" }, { args: {} }),
        (err) => {
            assert.match(err.message, /Pause on new work is ENGAGED/);
            assert.match(err.message, /\(DEGRADED:/);
            return true;
        },
    );
    await assert.rejects(
        () => handlers["command.execute.before"]({ command: "implement", sessionID: "s", arguments: "" }, { parts: [] }),
        /\(DEGRADED:[\s\S]*refused: dispatch command \/implement\./,
    );
    // in-flight continuation surfaces are still open under a degraded pause
    await handlers["command.execute.before"]({ command: "resume-task", sessionID: "s", arguments: "" }, { parts: [] });
});

test("plugin: dispatch commands blocked when engaged, write-task/status pass", async (t) => {
    const { mod, handlers } = await pluginHarness(t);
    mod.engage("x");
    for (const cmd of BLOCKED_DISPATCH_COMMANDS) {
        await assert.rejects(
            () => handlers["command.execute.before"]({ command: cmd, sessionID: "s", arguments: "" }, { parts: [] }),
            (err) => {
                assert.match(err.message, /Pause on new work is ENGAGED/);
                assert.match(err.message, new RegExp(`refused: dispatch command /${cmd}\\.`));
                return true;
            },
        );
    }
    // write-task, resume-task, status, task-list, coordination -> pass
    // (resume-task is deliberately NOT command-blocked; its ready->working
    // gate is in JS activateCoordinationTask, so continuation stays available)
    for (const cmd of ["write-task", "resume-task", "status", "task-list", "coordination", "session-start", "task-closeout"]) {
        await handlers["command.execute.before"]({ command: cmd, sessionID: "s", arguments: "" }, { parts: [] });
    }
});

// commandFrontmatter returns the raw frontmatter block of <dir>/<name>.md, or
// null when the file has none.
function commandFrontmatter(dir, name) {
    const match = /^---\r?\n([\s\S]*?)\r?\n---(?:\r?\n|$)/.exec(readFileSync(join(dir, `${name}.md`), "utf8"));
    return match ? match[1] : null;
}

// commandNames lists every command file in a command directory, sorted.
function commandNames(dir) {
    return readdirSync(dir)
        .filter((entry) => entry.endsWith(".md"))
        .map((entry) => basename(entry, ".md"))
        .sort();
}

// subtaskCommands derives the commands that declare `subtask: true` in their
// frontmatter. Such a command is executed as a CHILD TASK, i.e. through the
// TaskTool seam, not the command seam. The set is read from the rendered
// surface rather than hard-coded: this IS the documented way to re-derive it.
function subtaskCommands() {
    return commandNames(COMMANDS_DIR).filter((name) => {
        const frontmatter = commandFrontmatter(COMMANDS_DIR, name);
        return frontmatter !== null && /^subtask:[ \t]*true[ \t]*$/m.test(frontmatter);
    });
}

// command -> TaskTool chain. What this logic-level suite can observe is the
// two seams: the command event of a subtask command passes the command seam
// (it is not on the denylist), and the TaskTool dispatch it then performs is
// refused while engaged. The linkage "subtask: true => child task dispatch"
// is OpenCode runtime behaviour and is not executed here.
test("plugin: subtask commands pass the command seam and are refused at the TaskTool seam while engaged", async (t) => {
    const subtask = subtaskCommands();
    assert.deepEqual(
        subtask,
        SUBTASK_COMMANDS_DOCUMENTED,
        "the `subtask: true` set drifted from the documented list (update the docs and the list together)",
    );
    const { fx, mod, handlers, sentinel } = await pluginHarness(t);
    assertInside(sentinel, fx, "plugin fixture sentinel");
    mod.engage("maintenance");
    for (const command of subtask) {
        // Stage 1: the command event itself is not command-blocked...
        assert.equal(mod.isBlockedDispatchCommand(command), false, `/${command} must stay off the command denylist`);
        await handlers["command.execute.before"]({ command, sessionID: "s", arguments: "" }, { parts: [] });
        // Stage 2: ...but the child task it dispatches is refused.
        await assert.rejects(
            () => handlers["tool.execute.before"]({ tool: "task", sessionID: "s", callID: `c-${command}` }, { args: {} }),
            /Pause on new work is ENGAGED[\s\S]*TaskTool dispatch/,
        );
    }
    // Disengaged: both stages pass for the whole set.
    mod.disengage();
    for (const command of subtask) {
        await handlers["command.execute.before"]({ command, sessionID: "s", arguments: "" }, { parts: [] });
        await handlers["tool.execute.before"]({ tool: "task", sessionID: "s", callID: `c-${command}` }, { args: {} });
    }
});

// === regression matrix (the contract as implemented) ========================
//
// One row per statement the help text and the operating contract make. These
// tests pin what IS; none of them widens what is blocked.

test("matrix: the denylist is exactly the five documented names, matched exactly and case-sensitively", async (t) => {
    const { mod } = await contractHarness(t);
    const { isBlockedDispatchCommand, PAUSE_BLOCKED_DISPATCH_COMMANDS } = mod;
    assert.deepEqual(
        [...PAUSE_BLOCKED_DISPATCH_COMMANDS],
        ["implement", "implement-goal", "research", "solution-brief", "deep-research"],
    );
    for (const name of BLOCKED_DISPATCH_COMMANDS) {
        assert.equal(isBlockedDispatchCommand(name), true, `${name} must be refused`);
        assert.equal(isBlockedDispatchCommand(`/${name}`), true, `/${name} must be refused`);
        assert.equal(isBlockedDispatchCommand(`  /${name}  `), true, `whitespace around /${name} is tolerated`);
    }
    // Near misses never match: no case folding, no separator folding, no
    // prefix, suffix or substring match. In particular, blocking
    // /deep-research does not block every "deep research" spelling.
    const nearMisses = [
        "Deep-Research",
        "DEEP-RESEARCH",
        "deep_research",
        "deep research",
        "deep-researchx",
        "xdeep-research",
        "Implement",
        "IMPLEMENT",
        "implement-goall",
        "ximplement",
        "Research",
        "researcher",
        "re-search",
        "Solution-Brief",
        "solutionbrief",
        "solution-brief-x",
    ];
    for (const name of nearMisses) {
        assert.equal(isBlockedDispatchCommand(name), false, `"${name}" must not match the denylist`);
        assert.equal(isBlockedDispatchCommand(`/${name}`), false, `"/${name}" must not match the denylist`);
    }
    assert.equal(isBlockedDispatchCommand(""), false, "the empty name never matches");
    assert.equal(isBlockedDispatchCommand(null), false, "a non-string never matches");
});

test("matrix: the documented `subtask: true` list is exactly what the rendered command surface declares", async (t) => {
    const subtask = subtaskCommands();
    assert.deepEqual(
        subtask,
        SUBTASK_COMMANDS_DOCUMENTED,
        "the `subtask: true` set drifted from the documented list (update the docs and the list together)",
    );
    for (const name of SUBTASK_COMMANDS_DOCUMENTED) {
        assert.ok(existsSync(join(COMMANDS_DIR, `${name}.md`)), `/${name} must exist as a command file`);
    }
    // The two documented lists do not overlap: a denylist command is refused
    // at the command seam and is not a child-task command.
    for (const name of BLOCKED_DISPATCH_COMMANDS) {
        assert.equal(subtask.includes(name), false, `/${name} is on the denylist and must not also declare subtask: true`);
    }
});

test("matrix: no unrelated blocklist expansion — the command seam refuses exactly the five names across the whole rendered surface", async (t) => {
    const { mod, handlers } = await pluginHarness(t);
    mod.engage("maintenance");
    const every = commandNames(COMMANDS_DIR);
    assert.ok(
        every.length > SUBTASK_COMMANDS_DOCUMENTED.length + BLOCKED_DISPATCH_COMMANDS.length,
        `expected a real command surface, found ${every.length} commands`,
    );
    const refused = [];
    for (const name of every) {
        assert.equal(
            mod.isBlockedDispatchCommand(name),
            BLOCKED_DISPATCH_COMMANDS.includes(name),
            `${name}: the exported predicate disagrees with the documented denylist`,
        );
        let refusal = null;
        try {
            await handlers["command.execute.before"]({ command: name, sessionID: "s", arguments: "" }, { parts: [] });
        } catch (err) {
            refusal = err;
        }
        if (BLOCKED_DISPATCH_COMMANDS.includes(name)) {
            assert.ok(refusal, `/${name} must be refused at the command seam while engaged`);
            assert.match(refusal.message, new RegExp(`Pause on new work is ENGAGED[\\s\\S]*refused: dispatch command /${name}\\.`));
            refused.push(name);
        } else {
            assert.equal(refusal, null, `/${name} is not on the denylist and must be admitted by name, got: ${refusal}`);
        }
    }
    // Compared as sets: `refused` is in command-file order, the denylist in
    // its declared order.
    assert.deepEqual([...refused].sort(), [...BLOCKED_DISPATCH_COMMANDS].sort());
    assert.equal(refused.length, 5, "exactly the five denylist commands are refused at the command seam");
    // Every `subtask: true` command is among those admitted by name: its
    // refusal happens one stage later, at the child dispatch.
    for (const name of SUBTASK_COMMANDS_DOCUMENTED) {
        assert.ok(every.includes(name) && !refused.includes(name), `/${name} must be admitted by name and refused downstream`);
    }
});

test("matrix: a `subtask: true` command is admitted by name, then refused at its child-dispatch stage", async (t) => {
    const { fx, mod, handlers, sentinel } = await pluginHarness(t);
    assertInside(sentinel, fx, "plugin fixture sentinel");
    // the one command of the set whose live refusal has been observed
    // (headless run, 2026-11-23); the rest share its frontmatter and seam
    const command = "task-list";
    assert.equal(BLOCKED_DISPATCH_COMMANDS.includes(command), false);
    assert.equal(SUBTASK_COMMANDS_DOCUMENTED.includes(command), true);
    mod.engage("maintenance");
    // Stage 1 (command seam): admitted by name...
    await handlers["command.execute.before"]({ command, sessionID: "s", arguments: "" }, { parts: [] });
    // Stage 2 (the child task it spawns): refused.
    await assert.rejects(
        () => handlers["tool.execute.before"]({ tool: "task", sessionID: "s", callID: "c" }, { args: {} }),
        /Pause on new work is ENGAGED[\s\S]*TaskTool dispatch/,
    );
    // Control: disengaged, both stages pass.
    mod.disengage();
    await handlers["command.execute.before"]({ command, sessionID: "s", arguments: "" }, { parts: [] });
    await handlers["tool.execute.before"]({ tool: "task", sessionID: "s", callID: "c" }, { args: {} });
});

test("matrix: /pause-new-work itself stays reachable while engaged (command metadata, template and rendered)", async (t) => {
    for (const dir of [TEMPLATE_COMMANDS_DIR, COMMANDS_DIR]) {
        const frontmatter = commandFrontmatter(dir, "pause-new-work");
        assert.ok(frontmatter !== null, `${dir}/pause-new-work.md must carry frontmatter`);
        assert.match(frontmatter, /^agent:[ \t]*build[ \t]*$/m, `${dir}/pause-new-work.md must run in the calling session (agent: build)`);
        assert.match(frontmatter, /^subtask:[ \t]*false[ \t]*$/m, `${dir}/pause-new-work.md must not spawn a child task (subtask: false)`);
    }
    // Were it `subtask: true`, the child task it needs would be refused while
    // engaged and the pause could not be disengaged from inside OpenCode.
    const { mod, handlers } = await pluginHarness(t);
    mod.engage("maintenance");
    assert.equal(mod.isBlockedDispatchCommand("pause-new-work"), false);
    await handlers["command.execute.before"]({ command: "pause-new-work", sessionID: "s", arguments: "status" }, { parts: [] });
});

// === bgshell gate (Python port) ============================================

// Strengthened positive check: an absent sentinel permits a REAL launch — the
// wrapper and child processes actually run inside the sandbox, the job
// reaches a final state, the child's effect is observed, and no fixture
// process survives the test.
test("bgshell: absent sentinel -> real launch succeeds, the child runs in the sandbox, and no fixture process is left behind", async (t) => {
    const { sb, stateDir } = sandboxFixture(t);
    const spawned = await spawnAndSettle(t, { verb: "launch", sandbox: sb, stateRoot: stateDir });
    assertCleanSpawn(spawned, sb, "launch");
    assert.equal(spawned.status.cwd, sb, "the job cwd defaults to the sandbox repo root");
    assert.doesNotMatch(spawned.out, /Pause on new work is ENGAGED/);
    assert.equal(existsSync(join(stateDir, SENTINEL_NAME)), false, "a permitted launch never creates a sentinel");
    // Every fixture process is gone, so the sandbox is removable.
    rmSync(sb, { recursive: true, force: true });
    assert.equal(existsSync(sb), false, "the sandbox must be removable once the job settled");
});

test("bgshell: absent sentinel -> resume of a finished job really re-spawns it", async (t) => {
    const { sb, stateDir } = sandboxFixture(t);
    const spawned = await spawnAndSettle(t, { verb: "resume", sandbox: sb, stateRoot: stateDir });
    assertCleanSpawn(spawned, sb, "resume");
    assert.equal(spawned.job.attempt, 2, "resume must bump the attempt counter");
});

test("bgshell: absolute OPENCODE_STATE_ROOT override wins over the repo default (both directions)", async (t) => {
    // Direction A: engaged ONLY at the override; the repo default is empty.
    const a = sandboxFixture(t);
    const overrideA = join(a.sb, "override-state");
    seedSentinel(join(overrideA, SENTINEL_NAME), JSON.stringify({ reason: "x" }));
    const refused = runBgshell(["launch", "--session", "s", "--job", "j", "--", "sh", "-c", "sleep 30"], {
        sandbox: a.sb,
        stateRoot: overrideA,
    });
    assert.notEqual(refused.status, 0, "an engaged override must refuse even though the repo default is empty");
    assert.match(refusalText(refused), /Pause on new work is ENGAGED/);
    assert.equal(existsSync(join(a.sb, "tmp", "agent-runs", "s", "bg-jobs", "j")), false);

    // Direction B: engaged ONLY at the repo default; the override is empty.
    const b = sandboxFixture(t);
    writeFileSync(b.sentinel, JSON.stringify({ reason: "x" }));
    const overrideB = join(b.sb, "empty-state");
    mkdirSync(overrideB, { recursive: true });
    const spawned = await spawnAndSettle(t, { verb: "launch", sandbox: b.sb, stateRoot: overrideB });
    assertCleanSpawn(spawned, b.sb, "launch");
});

test("bgshell: engaged sentinel -> launch refused before any job state is written", (t) => {
    const { sb, stateDir, sentinel } = sandboxFixture(t);
    writeFileSync(sentinel, JSON.stringify({ reason: "x" }));
    const r = runBgshell(["launch", "--session", "s", "--job", "j", "--", "sh", "-c", "sleep 30"], {
        sandbox: sb,
        stateRoot: stateDir,
    });
    assert.notEqual(r.status, 0, "engaged sentinel: launch must exit non-zero");
    const combined = refusalText(r);
    assert.match(combined, /Pause on new work is ENGAGED/);
    assert.match(combined, /bgshell launch/);
    assert.equal(existsSync(join(sb, "tmp", "agent-runs", "s", "bg-jobs", "j")), false, "a refused launch must not create the job dir");
});

test("bgshell: engaged sentinel -> resume refused before the job state changes", (t) => {
    const { sb, stateDir, sentinel } = sandboxFixture(t);
    writeFileSync(sentinel, JSON.stringify({ reason: "x" }));
    // resume needs a finished job to exist; without one it fails on "Job state
    // not found" BEFORE the gate. So seed a minimal finished job.
    const jobFile = seedFinishedJob(sb);
    const before = readFileSync(jobFile, "utf8");
    const r = runBgshell(["resume", "--session", "s", "--job", "j"], { sandbox: sb, stateRoot: stateDir });
    assert.notEqual(r.status, 0, "engaged sentinel: resume must exit non-zero");
    const combined = refusalText(r);
    assert.match(combined, /Pause on new work is ENGAGED/);
    assert.match(combined, /bgshell resume/);
    assert.equal(readFileSync(jobFile, "utf8"), before, "a refused resume must leave the job state untouched");
});

test("bgshell: directory sentinel -> refused as degraded", (t) => {
    const { sb, stateDir, sentinel } = sandboxFixture(t);
    mkdirSync(sentinel, { recursive: true });
    const r = runBgshell(["launch", "--session", "s", "--job", "j", "--", "sh", "-c", "sleep 30"], {
        sandbox: sb,
        stateRoot: stateDir,
    });
    const combined = refusalText(r);
    assert.notEqual(r.status, 0);
    assert.match(combined, /Pause on new work is ENGAGED \(degraded: could not read pause sentinel/);
    assert.match(combined, /refused: bgshell launch/);
    assert.equal(existsSync(join(sb, "tmp", "agent-runs", "s", "bg-jobs", "j")), false);
});

test("bgshell: unreadable (perm denied) sentinel -> refused as degraded", (t) => {
    if (!permissionEnforced(t)) return;
    const { sb, stateDir, sentinel } = sandboxFixture(t);
    writeFileSync(sentinel, JSON.stringify({ reason: "x" }));
    chmodSync(sentinel, 0o000);
    try {
        const r = runBgshell(["launch", "--session", "s", "--job", "j", "--", "sh", "-c", "sleep 30"], {
            sandbox: sb,
            stateRoot: stateDir,
        });
        const combined = refusalText(r);
        assert.notEqual(r.status, 0);
        assert.match(combined, /Pause on new work is ENGAGED \(degraded: could not read pause sentinel/);
    } finally {
        chmodSync(sentinel, 0o644); // restore so the fixture cleanup can delete it
    }
});

test("bgshell: malformed, empty and non-UTF-8 sentinels -> refused WITHOUT the degraded note", (t) => {
    const { sb, stateDir, sentinel } = sandboxFixture(t);
    const bodies = [
        ["malformed JSON", "{not valid json"],
        ["empty body", "   \n"],
        ["non-UTF-8 bytes", Buffer.from([0xff, 0xfe, 0x00, 0x81])],
    ];
    for (const [label, body] of bodies) {
        writeFileSync(sentinel, body);
        const r = runBgshell(["launch", "--session", "s", "--job", "j", "--", "sh", "-c", "sleep 30"], {
            sandbox: sb,
            stateRoot: stateDir,
        });
        const combined = refusalText(r);
        assert.notEqual(r.status, 0, `${label}: must refuse`);
        assert.match(combined, /Pause on new work is ENGAGED\./, `${label}: engaged without a degraded suffix`);
        assert.doesNotMatch(combined, /degraded/, `${label}: content is advisory, not a degraded read`);
    }
});

test("bgshell: both writer timestamp precisions -> refused", (t) => {
    const { sb, stateDir, sentinel } = sandboxFixture(t);
    for (const engagedAt of ["2026-11-25T09:00:00Z", "2026-11-25T09:00:00.123Z"]) {
        writeFileSync(sentinel, JSON.stringify({ engaged_at: engagedAt, reason: "maintenance" }));
        const r = runBgshell(["launch", "--session", "s", "--job", "j", "--", "sh", "-c", "sleep 30"], {
            sandbox: sb,
            stateRoot: stateDir,
        });
        assert.notEqual(r.status, 0, `engaged_at ${engagedAt}: must refuse`);
        assert.match(refusalText(r), /Pause on new work is ENGAGED/);
    }
});

// The stop path is deliberately UNTOUCHED by the pause: stopping is not new work.
test("bgshell: engaged sentinel -> stop is not gated", (t) => {
    const { sb, stateDir, sentinel } = sandboxFixture(t);
    writeFileSync(sentinel, JSON.stringify({ reason: "x" }));
    seedFinishedJob(sb);
    const r = runBgshell(["stop", "--session", "s", "--job", "j"], { sandbox: sb, stateRoot: stateDir });
    const combined = refusalText(r);
    assert.equal(r.status, 0, `stop must stay available while engaged:\n${combined}`);
    assert.doesNotMatch(combined, /Pause on new work is ENGAGED/);
    const stopped = JSON.parse(r.stdout);
    assert.ok(stopped.stop_requested_at, "stop must still record its request");
});

// The Python port's pause_refuse() echoes the advisory `at <engaged_at>` and
// `reason: <reason>` lines, the way the JS contract's formatRefusal() does, so
// an operator refused by bgshell can see why the pause is on and since when.
//
// Evidence at baseline (2026-11-25, HEAD d915c0f) for a sentinel
// {"engaged_at":"2026-11-25T09:00:00.000Z","reason":"maintenance"}: exactly
//   Pause on new work is ENGAGED.
//     refused: bgshell launch (session=s, job=j).
test("bgshell: refusal carries the advisory reason and engaged_at", (t) => {
    const { sb, stateDir, sentinel } = sandboxFixture(t);
    writeFileSync(sentinel, JSON.stringify({ engaged_at: "2026-11-25T09:00:00.000Z", reason: "maintenance" }));
    const r = runBgshell(["launch", "--session", "s", "--job", "j", "--", "sh", "-c", "sleep 30"], {
        sandbox: sb,
        stateRoot: stateDir,
    });
    const combined = refusalText(r);
    assert.notEqual(r.status, 0);
    assert.match(combined, /^Pause on new work is ENGAGED at 2026-11-25T09:00:00\.000Z\.$/m, `refusal must carry the advisory engaged_at; got:\n${combined}`);
    assert.match(combined, /^  reason: maintenance$/m, `refusal must carry the advisory reason; got:\n${combined}`);
    assert.match(combined, /refused: bgshell launch/);
    assert.doesNotMatch(combined, /degraded/, "a readable sentinel is not a degraded read");
    assert.equal(existsSync(join(sb, "tmp", "agent-runs", "s", "bg-jobs", "j")), false, "a refused launch must not create the job dir");
});

// What the Python port echoes is deliberately narrow (pause_advisory()): a
// field of a JSON object whose value is a non-empty, single-line string of
// printable characters. Everything else is left out, and the refusal is raised
// regardless: sentinel content can decorate the refusal, never weaken it or
// rearrange it (a control character or a bidi override could).
test("bgshell: refusal echoes only what parses safely, and refuses all of it", (t) => {
    const { sb, stateDir, sentinel } = sandboxFixture(t);
    const jobDir = join(sb, "tmp", "agent-runs", "s", "bg-jobs", "j");
    // Unicode categories the refusal must never carry from the sentinel:
    // control and format characters, lone surrogates, line/paragraph
    // separators. The refusal's own line breaks are removed before the check.
    const unsafe = /[\p{Cc}\p{Cf}\p{Cs}\p{Zl}\p{Zp}]/u;
    const refusalHead = (combined) => (combined.match(/^Pause on new work is ENGAGED.*$/m) || ["(no refusal line)"])[0];
    const plain = "Pause on new work is ENGAGED.";
    const stamp = "2026-11-25T09:00:00Z";
    const at = `Pause on new work is ENGAGED at ${stamp}.`;
    // A valid sentinel whose top-level object wraps a "pad" nested `brackets`
    // deep. The reader counts the top-level object as level 1, so the deepest
    // container of nested(n) is level n + 1.
    const nested = (brackets) => `{"reason": "maintenance", "pad": ${"[".repeat(brackets)}${"]".repeat(brackets)}}`;
    // PAUSE_MAX_NESTING_DEPTH in bgshell_job.py. Pinned here on purpose.
    const cap = 32;
    const cases = [
        // [label, sentinel body, expected refusal head, expected "reason:" line (null = none)]
        ["reason only", JSON.stringify({ reason: "maintenance" }), plain, "  reason: maintenance"],
        ["engaged_at only", JSON.stringify({ engaged_at: stamp }), at, null],
        ["seconds and fractional precision", JSON.stringify({ engaged_at: "2026-11-25T09:00:00.123456Z", reason: "maintenance" }), "Pause on new work is ENGAGED at 2026-11-25T09:00:00.123456Z.", "  reason: maintenance"],
        ["non-string fields", JSON.stringify({ engaged_at: 1764061200, reason: ["maintenance"], nested: { reason: "maintenance" } }), plain, null],
        ["null and empty-string fields", JSON.stringify({ engaged_at: null, reason: "" }), plain, null],
        ["multi-line reason", JSON.stringify({ engaged_at: stamp, reason: "line one\nline two" }), at, null],
        ["carriage return in the reason", JSON.stringify({ reason: "maintenance\rreplayed" }), plain, null],
        ["terminal escape in the reason", JSON.stringify({ engaged_at: stamp, reason: "\u001b[31mred" }), at, null],
        ["bidi override in engaged_at", JSON.stringify({ engaged_at: `${stamp}\u202e`, reason: "maintenance" }), plain, "  reason: maintenance"],
        ["lone surrogate escape in the reason", '{"reason": "bad \\ud800"}', plain, null],
        ["line separator in the reason", JSON.stringify({ reason: "line two" }), plain, null],
        ["paragraph separator in engaged_at", JSON.stringify({ engaged_at: `${stamp}\u2029`, reason: "maintenance" }), plain, "  reason: maintenance"],
        ["a JSON array at the top level", '[{"reason": "maintenance"}]', plain, null],
        ["a JSON string at the top level", '"maintenance"', plain, null],
        ["a JSON literal at the top level", "null", plain, null],
        ["malformed JSON", '{"reason": "maintenance",}', plain, null],
        // Nesting has a cap of its own in the reader (PAUSE_MAX_NESTING_DEPTH,
        // 32), answered by a scan that does not recurse. Deeper than the cap
        // is treated like malformed JSON: nothing is echoed, and the parser
        // is never handed the text. The cap, not the parser, is what refuses
        // these on every interpreter. json.loads' own nesting limit is no
        // constant. On some interpreters it is a recursion count, which the
        // stack does not change: CPython 3.12.3 stops near 10,000 levels at
        // 8 MiB of stack and at 64 MiB alike. On others it is the process's
        // remaining C stack: CPython 3.14.4 parses 100,000 levels at 16 MiB
        // and fails at 8 MiB. A case that relied on the parser to fail
        // passed locally on 3.12 and failed on hosted CI for that reason
        // (2026-12-04). At and below the cap the body is parsed as usual.
        ["nesting exactly at the cap (deepest container is level 32)", nested(cap - 1), plain, "  reason: maintenance"],
        ["nesting one past the cap (level 33)", nested(cap), plain, null],
        ["nesting far past the cap (100,000 brackets)", nested(100000), plain, null],
        // Brackets and an escaped quote inside a string are text, not nesting:
        // a scan that lost track of strings would count these and go silent.
        [
            "brackets and an escaped quote inside a string are not nesting",
            `{"reason": "maintenance", "note": "a \\" then ${"[".repeat(cap * 2)}${"]".repeat(cap * 2)}"}`,
            plain,
            "  reason: maintenance",
        ],
        // The other direction: a string value that ends in an escaped
        // backslash closes at its quote. A scan that stayed inside it would
        // not count the nesting after it, and on an interpreter with stack to
        // spare (CPython 3.14) the parser would then take the whole body.
        [
            "an escaped backslash before the closing quote, then nesting far past the cap",
            `{"reason": "maintenance", "note": "tail \\\\", "pad": ${"[".repeat(100000)}${"]".repeat(100000)}}`,
            plain,
            null,
        ],
        // The same string value with nesting the parser can take anywhere,
        // at the cap and one past it. These two rows are what catches a
        // tracker that stayed inside the string on every interpreter: it
        // would not count the nesting after the string, the parser would be
        // handed a body of 32 or 33 levels and take it on any of them, and
        // the second row would see its reason echoed. The 100,000-level row
        // above catches that tracker only where the parser itself can take
        // the depth (CPython 3.14). On 3.12 the parser's own limit refuses
        // the body, which hides the defect. At the cap the body is still
        // accepted, with its reason.
        [
            "an escaped backslash before the closing quote, then nesting exactly at the cap (level 32)",
            `{"reason": "maintenance", "note": "tail \\\\", "pad": ${"[".repeat(cap - 1)}${"]".repeat(cap - 1)}}`,
            plain,
            "  reason: maintenance",
        ],
        [
            "an escaped backslash before the closing quote, then nesting one past the cap (level 33)",
            `{"reason": "maintenance", "note": "tail \\\\", "pad": ${"[".repeat(cap)}${"]".repeat(cap)}}`,
            plain,
            null,
        ],
        // A closing bracket with nothing open is malformed, and it comes
        // first: the scan stops there and leaves it to the parser, which
        // rejects the text without recursing into what follows.
        ["a closing bracket with nothing open", '{"reason": "maintenance"}}', plain, null],
        ["a closing bracket with nothing open, then nesting far past the cap", `]${nested(100000)}`, plain, null],
    ];
    for (const [label, body, expectedHead, expectedReason] of cases) {
        writeFileSync(sentinel, body);
        const r = runBgshell(["launch", "--session", "s", "--job", "j", "--", "sh", "-c", "sleep 30"], {
            sandbox: sb,
            stateRoot: stateDir,
        });
        const combined = refusalText(r);
        assert.notEqual(r.status, 0, `${label}: must refuse`);
        assert.equal(refusalHead(combined), expectedHead, `${label}: refusal head; got:\n${combined}`);
        if (expectedReason === null) {
            assert.doesNotMatch(combined, /^  reason: /m, `${label}: no reason line must be echoed; got:\n${combined}`);
        } else {
            assert.match(combined, new RegExp(`^  reason: ${expectedReason.slice("  reason: ".length)}$`, "m"), `${label}: reason line; got:\n${combined}`);
        }
        assert.match(combined, /refused: bgshell launch/, `${label}: it must be the pause refusal`);
        assert.doesNotMatch(combined, /degraded/, `${label}: a readable sentinel is not a degraded read`);
        assert.doesNotMatch(combined.replace(/\n/g, ""), unsafe, `${label}: sentinel text must not reach the terminal unprintable`);
        assert.equal(existsSync(jobDir), false, `${label}: a refused launch must not create the job dir`);
    }
});

test("bgshell: a refused resume carries the advisory reason and engaged_at too", (t) => {
    const { sb, stateDir, sentinel } = sandboxFixture(t);
    writeFileSync(sentinel, JSON.stringify({ engaged_at: "2026-11-25T09:00:00Z", reason: "maintenance" }));
    const jobFile = seedFinishedJob(sb);
    const before = readFileSync(jobFile, "utf8");
    const r = runBgshell(["resume", "--session", "s", "--job", "j"], { sandbox: sb, stateRoot: stateDir });
    const combined = refusalText(r);
    assert.notEqual(r.status, 0);
    assert.match(combined, /^Pause on new work is ENGAGED at 2026-11-25T09:00:00Z\.$/m, `refusal must carry the advisory engaged_at; got:\n${combined}`);
    assert.match(combined, /^  reason: maintenance$/m, `refusal must carry the advisory reason; got:\n${combined}`);
    assert.match(combined, /refused: bgshell resume/);
    assert.equal(readFileSync(jobFile, "utf8"), before, "a refused resume must leave the job state untouched");
});

// FAILING EXPECTATION — recorded, deliberately skipped, NOT green.
//
// The contract returns a relative OPENCODE_STATE_ROOT verbatim, so the sentinel
// path is re-resolved against process.cwd() on EVERY call. In a long-lived
// process a cwd change silently moves the sentinel: a pause that was engaged
// reads as disengaged afterwards (and a disengaged repo as engaged). The fix
// is to normalize a relative override against the process cwd once, the way
// the Go verb now does (TestPauseStateRoot_RelativeOverrideIsNormalizedAgainstProcessCwd).
//
// STILL FAILING, and it cannot be fixed in slice 3: the contract module is a
// core template, and internal/eslink/corpus_test.go pins the byte digest of
// the core .js/.mjs corpus (TestGate4_CorpusGoldenPins). Any edit to
// templates/core/.opencode/scripts/pause-new-work.js turns that test red until
// the digest is re-pinned, which is slice 5's render-and-re-pin step. So this
// expectation is carried to slice 5, together with the atomic sentinel write
// for the JS engage() and the refusal wording. That slice deletes the guard
// line to turn this body on.
//
// Evidence captured at baseline (2026-11-25, HEAD d915c0f, targeted
// `node --test tests/scripts/pause-new-work.test.js` with the skip removed):
// in ONE node process, engage() from <fixture>/work with
// OPENCODE_STATE_ROOT=rel-state wrote <fixture>/work/rel-state/pause-new-work.json;
// after process.chdir(<fixture>/elsewhere) the same module instance reported
// { path: "rel-state/pause-new-work.json", state: { engaged: false } }.
test("contract: FAILING EXPECTATION (carried to slice 5) -> a relative override names one destination for the life of the process", (t) => {
    if (skipFailingExpectation(t, "failing expectation carried to slice 5 (blocked by the eslink corpus digest pin): a relative OPENCODE_STATE_ROOT is re-resolved against process.cwd() on every call (evidence in the comment above)")) return;
    const { fx, url } = contractTree(t);
    const work = join(fx, "work");
    const elsewhere = join(fx, "elsewhere");
    mkdirSync(work, { recursive: true });
    mkdirSync(elsewhere, { recursive: true });
    assertInside(join(work, "rel-state", SENTINEL_NAME), fx, "relative override sentinel");
    const result = probeContract({
        url,
        op: "engage-chdir-read",
        args: ["maintenance", elsewhere],
        cwd: work,
        env: probeEnv("rel-state"),
    });
    assert.equal(result.state.engaged, true, `an engaged pause must stay engaged after a cwd change; got ${JSON.stringify(result)}`);
    assert.ok(isAbsolute(result.path), `the sentinel path must be normalized to an absolute path; got ${JSON.stringify(result)}`);
});

// === state-lib activation gate =============================================

test("state-lib: gate narrows to ready->working (in-flight working continuation NOT blocked)", async (t) => {
    const w = await stateLibWorld(t);
    const readyCard = w.writeCard("pw-ready", { status: "ready" });
    const workingCard = w.writeCard("pw-working", OWNED_WORKING);
    w.bind("sid-owner", "owner-a");
    w.engage("maintenance");

    // ready + engaged -> the pause gate fires (NEW dispatch refused) before any mutation.
    const readyBefore = readFileSync(readyCard, "utf8");
    assert.throws(() => w.lib.activateCoordinationTask("sid-owner", "pw-ready", {}), pauseRefusal(/ready -> working for task pw-ready\)\./));
    assert.equal(readFileSync(readyCard, "utf8"), readyBefore, "a refused activation must not mutate the card");

    // working + engaged, same owner -> continuation, not new work.
    const resumed = w.lib.activateCoordinationTask("sid-owner", "pw-working", {});
    assert.equal(resumed.took_over, false);
    assert.equal(resumed.task.status, "working");
    assert.equal(lastEvent(readCard(workingCard)), "task_resumed");

    // disengage: the ready task is no longer pause-refused; the downstream
    // dispatch backstop decides (no design-readiness envelope here).
    w.disengage();
    assert.throws(() => w.lib.activateCoordinationTask("sid-owner", "pw-ready", {}), (err) => {
        notPauseRefusal(err);
        assert.match(err.message, /F3 dispatch backstop refused ready -> working for task pw-ready/);
        return true;
    });
});

// A directory sentinel is a deterministic degraded read (no permission
// dependence): the gate must still refuse new dispatch, with the DEGRADED note.
test("state-lib: degraded sentinel -> ready->working still refused, working continuation still permitted", async (t) => {
    const w = await stateLibWorld(t);
    w.writeCard("pw-ready", { status: "ready" });
    w.writeCard("pw-working", OWNED_WORKING);
    w.bind("sid-owner", "owner-a");
    mkdirSync(w.sentinel, { recursive: true });
    assert.equal(w.contract.readPauseState().degraded, true);

    assert.throws(() => w.lib.activateCoordinationTask("sid-owner", "pw-ready", {}), pauseRefusal(/\(DEGRADED:[\s\S]*ready -> working for task pw-ready\)\./));
    const resumed = w.lib.activateCoordinationTask("sid-owner", "pw-working", {});
    assert.equal(resumed.took_over, false);
    assert.equal(resumed.task.status, "working");
});

// The ownership scenario, run once engaged and once disengaged: the pause
// must make no difference to in-flight ownership rules.
async function runOwnershipScenario(t, { engaged }) {
    const w = await stateLibWorld(t);
    const cardPath = w.writeCard("pw-owned", OWNED_WORKING);
    w.bind("sid-owner", "owner-a");
    w.bind("sid-other", "other-b");
    if (engaged) w.engage("maintenance");

    // 1. the owner re-entering its own task is continuation
    const resumed = w.lib.activateCoordinationTask("sid-owner", "pw-owned", {});
    assert.equal(resumed.took_over, false);
    assert.equal(resumed.previous_active_session_alias, null);
    let card = readCard(cardPath);
    assert.equal(card.status, "working");
    assert.equal(card.active_session_alias, "owner-a");
    assert.equal(lastEvent(card), "task_resumed");

    // 2. another session without an explicit takeover is refused by the
    //    ownership guard — never by the pause gate — and the card is untouched.
    const beforeAttempt = readFileSync(cardPath, "utf8");
    assert.throws(
        () => w.lib.activateCoordinationTask("sid-other", "pw-owned", {}),
        (err) => {
            notPauseRefusal(err);
            assert.match(err.message, /already active in session owner-a/);
            return true;
        },
    );
    assert.equal(readFileSync(cardPath, "utf8"), beforeAttempt, "a refused takeover must not mutate the card");

    // 3. an explicit takeover is continuation too
    const taken = w.lib.activateCoordinationTask("sid-other", "pw-owned", { forceTakeover: true });
    assert.equal(taken.took_over, true);
    assert.equal(taken.previous_active_session_alias, "owner-a");
    card = readCard(cardPath);
    assert.equal(card.status, "working");
    assert.equal(card.active_session_alias, "other-b");
    assert.deepEqual([...card.session_aliases].sort(), ["other-b", "owner-a"]);
    assert.equal(lastEvent(card), "task_taken_over");

    // 4. the previous owner is now the outsider
    assert.throws(
        () => w.lib.activateCoordinationTask("sid-owner", "pw-owned", {}),
        (err) => {
            notPauseRefusal(err);
            assert.match(err.message, /already active in session other-b/);
            return true;
        },
    );
}

test("state-lib: owned working task -> owner resumes, another session needs an explicit takeover; the pause blocks neither", async (t) => {
    await runOwnershipScenario(t, { engaged: true });
});

test("state-lib: owned working task -> identical ownership rules with the pause disengaged", async (t) => {
    await runOwnershipScenario(t, { engaged: false });
});

// Alias-repair qualification of ownerless normalization: a working card with
// exactly one historical alias and a claim time gets that alias restored as
// the active owner, so it is in-flight work rather than a new dispatch.
test("state-lib: alias-repaired owner -> the sole historical alias is restored and resumes under the pause", async (t) => {
    const w = await stateLibWorld(t);
    // No active_session_alias on disk.
    const cardPath = w.writeCard("pw-repaired", {
        status: "working",
        session_aliases: ["owner-a"],
        claimed_at: "2026-11-25T09:00:00Z",
    });
    w.bind("sid-owner", "owner-a");
    w.bind("sid-other", "other-b");
    w.engage("maintenance");

    const observed = w.lib.readCoordinationTask("sid-owner", "pw-repaired");
    assert.equal(observed.task.status, "working", "a single-alias working card must stay in flight");
    assert.equal(observed.task.active_session_alias, "owner-a", "the normalizer restores the active owner from the sole alias");

    // The repaired owner resumes: continuation.
    const resumed = w.lib.activateCoordinationTask("sid-owner", "pw-repaired", {});
    assert.equal(resumed.took_over, false);
    let card = readCard(cardPath);
    assert.equal(card.status, "working");
    assert.equal(card.active_session_alias, "owner-a");
    assert.equal(lastEvent(card), "task_resumed");

    // Anyone else still needs the explicit takeover.
    assert.throws(
        () => w.lib.activateCoordinationTask("sid-other", "pw-repaired", {}),
        (err) => {
            notPauseRefusal(err);
            assert.match(err.message, /already active in session owner-a/);
            return true;
        },
    );
    const taken = w.lib.activateCoordinationTask("sid-other", "pw-repaired", { forceTakeover: true });
    assert.equal(taken.took_over, true);
    assert.equal(taken.previous_active_session_alias, "owner-a");
    card = readCard(cardPath);
    assert.equal(card.active_session_alias, "other-b");
    assert.equal(lastEvent(card), "task_taken_over");
});

// Claim-time qualification: a working card with an owner but no claimed_at
// borrows updated_at (or created_at), so it stays in flight.
test("state-lib: claim-time fallback -> a missing claimed_at is repaired from updated_at or created_at", async (t) => {
    const w = await stateLibWorld(t);
    w.writeCard("pw-fallback-updated", {
        status: "working",
        session_aliases: ["owner-a"],
        active_session_alias: "owner-a",
        updated_at: "2026-11-25T08:00:00Z",
    });
    w.writeCard("pw-fallback-created", {
        status: "working",
        session_aliases: ["owner-a"],
        active_session_alias: "owner-a",
        created_at: "2026-11-25T07:00:00Z",
    });
    w.bind("sid-owner", "owner-a");
    w.engage("maintenance");

    assert.equal(w.lib.readCoordinationTask("sid-owner", "pw-fallback-updated").task.claimed_at, "2026-11-25T08:00:00Z");
    assert.equal(w.lib.readCoordinationTask("sid-owner", "pw-fallback-created").task.claimed_at, "2026-11-25T07:00:00Z");
    for (const taskId of ["pw-fallback-updated", "pw-fallback-created"]) {
        const result = w.lib.activateCoordinationTask("sid-owner", taskId, {});
        assert.equal(result.took_over, false, `${taskId}: in-flight, not a takeover`);
        assert.equal(result.task.status, "working");
        assert.equal(lastEvent(result.task), "task_resumed");
    }
});

// Normalized-ready rule: a card STORED as working but lacking an unambiguous
// owner + claim time normalizes to ready, so resuming it is NEW admission and
// is pause-refused — even for the alias it still names.
test("state-lib: a working card that normalizes to ready -> pause-refused before any mutation; admitted only once disengaged", async (t) => {
    const w = await stateLibWorld(t);
    const claimed = "2026-11-25T09:00:00Z";
    const cases = [
        ["pw-no-alias", { status: "working", claimed_at: claimed }],
        ["pw-two-aliases", { status: "working", session_aliases: ["owner-a", "other-b"], claimed_at: claimed }],
        // the alias is repaired but no claim time (and no timestamps) exists
        ["pw-no-claim-time", { status: "working", session_aliases: ["owner-a"] }],
    ];
    w.bind("sid-owner", "owner-a");
    w.engage("maintenance");
    for (const [taskId, fields] of cases) {
        const cardPath = w.writeCard(taskId, fields);
        assert.equal(w.lib.readCoordinationTask("sid-owner", taskId).task.status, "ready", `${taskId} must normalize to ready`);
        const before = readFileSync(cardPath, "utf8");
        assert.throws(
            () => w.lib.activateCoordinationTask("sid-owner", taskId, {}),
            pauseRefusal(new RegExp(`ready -> working for task ${taskId}\\)\\.`)),
        );
        assert.equal(readFileSync(cardPath, "utf8"), before, `${taskId}: the pause refusal must not mutate the card`);
    }

    // Disengaged, the same cards are no longer pause-refused: the downstream
    // dispatch backstop decides (no design-readiness envelope here).
    w.disengage();
    for (const [taskId] of cases) {
        assert.throws(
            () => w.lib.activateCoordinationTask("sid-owner", taskId, {}),
            (err) => {
                notPauseRefusal(err);
                assert.match(err.message, new RegExp(`F3 dispatch backstop refused ready -> working for task ${taskId} `));
                return true;
            },
        );
    }
});
