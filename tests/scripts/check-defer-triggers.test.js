// Regression tests for the release-mode stdout-truncation defect in
// check-defer-triggers.mjs.
//
// CRUX (v0.22.0 release CI red): emitReleaseResult / emitReleasePrepResult write
// the full JSON envelope as a single process.stdout.write() and then call
// process.exit(). When stdout is a PIPE whose reader drains slowly enough to let
// the kernel pipe buffer fill (the release CI step is
// `node ... | tee tmp/release-defer-evaluator.json` — `tee` writes every read to
// a file AND its own stdout, so it is a "slow" reader), and the payload exceeds
// the ~64KiB pipe buffer, write() returns false at the buffer boundary and
// process.exit() fires BEFORE the remainder drains. The captured file is then
// truncated at exactly 65536 bytes and the downstream JSON.parse throws
// "Unterminated string in JSON at position ~65438".
//
// IMPORTANT — why this test spawns `node ... | tee` (a shell pipe) and NOT a
// plain spawnSync pipe capture: a plain spawnSync poll-drains the child's stdout
// pipe so aggressively that libuv pushes the whole payload through in a single
// .write() call and the truncation never appears. The defect only surfaces with
// a slow reader. `tee` is the exact CI reader and reproduces the 65536-byte
// truncation deterministically, so we mirror it here.
//
// Run:  vh-agent-harness exec node --test tests/scripts/check-defer-triggers.test.js
//       (or: node --test tests/scripts/check-defer-triggers.test.js)
//
// INVOCATION CONTRACT (usage errors). The checker used to ignore unknown
// options, positional arguments and unknown --mode values, to drop an option
// whose value was missing, and to let an option swallow a following option as
// its value. Those mistakes are now USAGE ERRORS: validated before anything is
// evaluated, reported on stderr, exit 64, nothing on stdout. The tests in the
// "INVOCATION CONTRACT" section below pin the parser (a pure helper) AND the
// real command: they spawn `node <script> …` and observe stdout, stderr and
// the exit status, because a parser assertion alone does not establish what
// the command does.

import { test } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, writeFileSync, readFileSync, readdirSync, readlinkSync, rmSync, existsSync } from "node:fs";
import { createHash } from "node:crypto";
import { tmpdir } from "node:os";
import { join, dirname } from "node:path";
import { spawnSync } from "node:child_process";
import { fileURLToPath, pathToFileURL } from "node:url";

const __dirname = dirname(fileURLToPath(import.meta.url));
const SCRIPT = join(__dirname, "..", "..", "templates", "core", ".opencode", "scripts", "check-defer-triggers.mjs");
const SCRIPT_URL = pathToFileURL(SCRIPT).href;

// Promoter-mode helpers under test (6-state classification + false-READY
// refusal). Top-level dynamic import keeps the same SCRIPT source-of-truth
// pointer the release-mode tests above use, so a stale generated .opencode/
// copy can never shadow the template under test. The O5_TMP git-subprocess
// helpers (gitCapture/gitSuccess/gitEnv/allocCaptureDir) are exercised via a
// separate scratch-copy import in the O5 block below (so repoRoot() resolves
// into the scratch dir, not the template source tree).
const {
    evaluateCandidate,
    classifyCardState,
    parseCliArgs,
    USAGE_EXIT,
} = await import(SCRIPT_URL);

// Linux default pipe buffer size. The defect truncated the piped capture at
// EXACTLY this many bytes (write() returned false here and the immediate
// process.exit() discarded the undrained remainder).
const PIPE_BUFFER_BYTES = 65536;

// Run `bodySrc` in a child node process whose stdout is piped through `tee` to a
// file — the EXACT CI capture shape (`node ... | tee tmp/release-defer-evaluator.json`).
// `tee` is a slow-enough pipe reader to expose the truncation; a fast poll-read
// (plain spawnSync pipe capture) hides it. Returns the captured file bytes + the
// tee pipeline's exit status. The CLI entry guard means importing the module
// does NOT auto-run main(), so we can invoke the emitters directly.
function emitViaTee(bodySrc) {
    const dir = mkdtempSync(join(tmpdir(), "cdt-emit-"));
    const helper = join(dir, "emit.mjs");
    const captured = join(dir, "captured.json");
    writeFileSync(
        helper,
        `import { emitReleaseResult, emitReleasePrepResult } from ${JSON.stringify(SCRIPT_URL)};\n${bodySrc}\n`,
    );
    // Use bash (not /bin/sh=dash) so `set -o pipefail` is honored — the pipeline
    // must return the NODE child's exit code, not tee's. CI runs under
    // `bash -eo pipefail`; mirroring that here makes the exit-code assertions
    // faithful. (dash lacks pipefail and aborts the whole pipeline on `set -o`.)
    const res = spawnSync(
        "bash",
        ["-c", `set -o pipefail; node ${JSON.stringify(helper)} | tee ${JSON.stringify(captured)} > /dev/null`],
        { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] },
    );
    return { captured: readFileSync(captured, "utf8"), status: res.status, stderr: res.stderr };
}

// A release-shaped envelope inflated past the 64KiB pipe buffer.
function bigReleaseEnvelope(recordCount) {
    const filler = "release_relevance=no disposition=disclose rationale bytes ".repeat(8);
    const records = [];
    for (let i = 0; i < recordCount; i++) {
        records.push({
            defer_id: `defer-stress-${i}`,
            release_relevance: "no",
            disposition: "disclose",
            metadata_state: "valid",
            rationale: filler,
        });
    }
    return {
        mode: "release",
        manifest_authority: true,
        classification: "clear",
        records,
        disclosures: [],
        accepted_overrides: [],
        refusals: [],
        blocking_ids: [],
        disclose_ids: [],
    };
}

test("emitReleaseResult: >64KiB payload round-trips through a tee-captured pipe (v0.22.0 regression)", () => {
    const payload = bigReleaseEnvelope(220);
    const expectedBytes = Buffer.byteLength(JSON.stringify(payload, null, 2) + "\n", "utf8");
    assert.ok(
        expectedBytes > PIPE_BUFFER_BYTES,
        `payload (${expectedBytes}B) must exceed the pipe buffer (${PIPE_BUFFER_BYTES}B) so the test actually exercises the truncation path`,
    );

    const { captured, stderr, status } = emitViaTee(`emitReleaseResult(${JSON.stringify(payload)});`);

    assert.equal(status, 0, `clear classification must exit 0; stderr: ${stderr}`);
    // Strongest form: the tee-captured file must be byte-equal to the FULL
    // serialized payload. Pre-fix it was exactly PIPE_BUFFER_BYTES (65536) and
    // the next assertion threw "Unterminated string in JSON at position ~65438".
    assert.equal(
        Buffer.byteLength(captured, "utf8"),
        expectedBytes,
        `tee-captured output must carry the full payload (${expectedBytes}B), not be truncated at the ${PIPE_BUFFER_BYTES}B pipe buffer`,
    );
    let parsed;
    assert.doesNotThrow(
        () => { parsed = JSON.parse(captured); },
        "tee-captured output must be complete, parseable JSON (pre-fix: 'Unterminated string in JSON at position ~65438')",
    );
    assert.equal(parsed.classification, "clear");
    assert.equal(parsed.records.length, 220);
});

test("emitReleaseResult: small payload still emits cleanly (write-callback must not regress the common case)", () => {
    const payload = { mode: "release", manifest_authority: true, classification: "clear", records: [] };
    const { captured, status } = emitViaTee(`emitReleaseResult(${JSON.stringify(payload)});`);
    assert.equal(status, 0);
    assert.deepEqual(JSON.parse(captured), payload);
});

test("emitReleaseResult: blocker classification exits 1 even when payload exceeds the pipe buffer", () => {
    const payload = bigReleaseEnvelope(220);
    payload.classification = "blocker";
    const { captured, status } = emitViaTee(`emitReleaseResult(${JSON.stringify(payload)});`);
    assert.equal(status, 1, "blocker must still surface its exit code after the full drain");
    assert.doesNotThrow(() => JSON.parse(captured), "blocker payload must still be complete + parseable through the tee pipe");
});

test("emitReleasePrepResult: >64KiB payload round-trips through a tee-captured pipe (same defect class)", () => {
    // emitReleasePrepResult builds its payload from (since, missing, draftStubRecords, extra);
    // inflate `missing` + `draftStubRecords` past the pipe buffer. With missing.length > 0
    // the classification is "blocker" → exit 1, and the payload must still drain fully.
    const filler = "x".repeat(2048);
    const missing = [];
    for (let i = 0; i < 64; i++) {
        missing.push({ defer_id: `defer-prep-${i}`, file: `defer-prep-${i}.json`, status: "ready", fired_targets: [filler] });
    }
    const bodySrc = `emitReleasePrepResult("HEAD~1", ${JSON.stringify(missing)}, ${JSON.stringify(missing)}, { firedCount: ${missing.length}, fog: [], cold: [] });`;

    const { captured, status } = emitViaTee(bodySrc);
    assert.ok(
        Buffer.byteLength(captured, "utf8") > PIPE_BUFFER_BYTES,
        `prep tee-captured output (${Buffer.byteLength(captured)}B) must exceed the pipe buffer — otherwise this test no longer exercises the path`,
    );
    assert.equal(status, 1, "missing.length > 0 → blocker → exit 1");
    assert.doesNotThrow(() => JSON.parse(captured), "prep tee-captured output must be complete + parseable");
});

// ---------------------------------------------------------------------------
// EVALUATOR ENVELOPE FIELD PINS (folded 2026-09-29, operator-approved wave-3).
// The envelope-field needles "accepted_overrides" and "disclose_ids" used to
// live in the readiness agent's content test (internal/cli/
// harness_dogfood_render_test.go assertManifestAuthorityContent) but were
// removed with the executable G7 prescription (the readiness agent no longer
// runs the evaluator or parses its envelope — see the O3 phase-honest note
// there). The fields remain real evaluator outputs consumed by the post-M
// surfaces (wrapper, releaser Step 3.3 item 4, CI), so they are re-pinned
// HERE, in the evaluator's own content tests: emitReleaseResult must
// round-trip both fields through the tee-captured pipe exactly as authored
// (faithful pass-through — no silent drop, rename, or reshape).
// ---------------------------------------------------------------------------

test("envelope field pin: emitReleaseResult round-trips accepted_overrides + disclose_ids (pass-through contract)", () => {
    const payload = {
        mode: "release",
        manifest_authority: true,
        classification: "disclose",
        records: [],
        disclosures: [
            { defer_id: "defer-disclose-pin", release_relevance: "no", disposition: "disclose", why: "pin fixture" },
        ],
        accepted_overrides: [
            {
                defer_id: "defer-override-pin",
                release_version: "v9.9.9",
                approved_by: "operator",
                approved_at: "2026-09-29T00:00:00Z",
                reason: "wave-3 envelope-field pin fixture",
            },
        ],
        refusals: [],
        blocking_ids: [],
        disclose_ids: ["defer-disclose-pin"],
    };
    const { captured, status } = emitViaTee(`emitReleaseResult(${JSON.stringify(payload)});`);
    assert.equal(status, 0, "disclose classification must exit 0");
    const parsed = JSON.parse(captured);
    // accepted_overrides: field present + faithful pass-through (array of
    // override records with the wrapper-ceremony shape).
    assert.ok(Array.isArray(parsed.accepted_overrides), "accepted_overrides must survive the emit as an array");
    assert.equal(parsed.accepted_overrides.length, 1, "accepted_overrides must not be silently dropped");
    assert.deepEqual(parsed.accepted_overrides[0], payload.accepted_overrides[0], "accepted_overrides entries must round-trip verbatim");
    // disclose_ids: field present + faithful pass-through (sorted id list the
    // post-M surfaces consume).
    assert.ok(Array.isArray(parsed.disclose_ids), "disclose_ids must survive the emit as an array");
    assert.deepEqual(parsed.disclose_ids, ["defer-disclose-pin"], "disclose_ids must round-trip verbatim");
    // Whole-envelope faithfulness (both pins in context).
    assert.deepEqual(parsed, payload, "emitReleaseResult must be a faithful pass-through of the authored envelope");
});

// Usage/help text: --since is advertised ONLY for the modes that consume it
// (promoter + release-prep). Release mode never reads options.since (it
// evaluates the committed manifest at the tagged commit, not a diff — the
// wrapper's forwarding was removed in 6598b99), so the global usage line must
// not carry an unqualified [--since <ref>].
test("usage text: --since is mode-qualified (promoter + release-prep only, never release)", () => {
    const res = spawnSync("node", [SCRIPT, "--help"], { encoding: "utf8" });
    assert.equal(res.status, 0, `--help must exit 0; stderr: ${res.stderr}`);
    const usageLine = res.stdout.split("\n")[0];
    assert.ok(usageLine.startsWith("usage: check-defer-triggers.mjs"), `first line must be the usage line; got:\n${usageLine}`);
    assert.ok(!usageLine.includes("--since"), `the global usage line must not advertise an unqualified --since; got:\n${usageLine}`);
    assert.ok(
        res.stdout.includes("--since <ref>: diff base for PROMOTER and RELEASE-PREP modes only"),
        `help text must carry the mode-qualified --since paragraph; got:\n${res.stdout}`,
    );
    assert.ok(
        res.stdout.includes("Release mode NEVER reads --since"),
        `the release-mode paragraph must state it never reads --since; got:\n${res.stdout}`,
    );
});

// ---------------------------------------------------------------------------
// PROMOTER MODE — 6-state classification + false-READY refusal.
//
// The promoter path used to collapse every non-met card into a single [hold]
// flag, so a promoter could not tell a genuine future-watch (valid-waiting)
// from noise (no trigger / unsupported) or a broken compound
// (malformed-compound) without reading every detail parenthetical. These
// tests pin the six distinct `state` values and the false-READY refusal:
// a compound any()/all() with an unparseable member must NOT surface READY
// even when its parseable members are met.
//
// evaluateCandidate takes `changedPaths` as an injected Set, so these cases
// are deterministic and do not touch git.
// ---------------------------------------------------------------------------

// Build a minimal task-card body shaped like /write-task output: only the
// fields the evaluator reads (task_id + owner_notes), plus an optional
// lifecycle status (defaults to omitting the field, matching the pre-status
// cards the rest of this suite uses).
function promoterCard(id, notes, status) {
    const card = { task_id: id, owner_notes: notes };
    if (status !== undefined) card.status = status;
    return card;
}

test("promoter classifyCardState: no trigger line → no-machine-trigger", () => {
    const r = evaluateCandidate("tasks/plain.json", promoterCard("plain", [
        "source:review-defer",
        "studied:2026-04-30",
    ]), "v0.1.0", new Set(["fileA.go"]));
    assert.equal(r.state, "no-machine-trigger");
    assert.equal(r.met, false);
    assert.equal(r.mode, "none");
    assert.deepEqual(r.details, []);
});

test("promoter classifyCardState: recognized path_touched IN diff → valid-fired (READY)", () => {
    const r = evaluateCandidate("tasks/fired.json", promoterCard("fired", [
        "source:review-defer",
        "trigger:path_touched(fileA.go)",
        "studied:2026-04-30",
    ]), "v0.1.0", new Set(["fileA.go"]));
    assert.equal(r.state, "valid-fired");
    assert.equal(r.met, true);
    assert.equal(r.details.length, 1);
    assert.equal(r.details[0].met, true);
    assert.equal(r.details[0].note, "touched");
    assert.equal(r.details[0].parseState, "recognized");
});

test("promoter classifyCardState: recognized path_touched NOT in diff → valid-waiting", () => {
    const r = evaluateCandidate("tasks/waiting.json", promoterCard("waiting", [
        "trigger:path_touched(fileA.go)",
    ]), "v0.1.0", new Set(["other.go"]));
    assert.equal(r.state, "valid-waiting");
    assert.equal(r.met, false);
    assert.equal(r.details[0].note, "not-touched-since-ref");
});

test("promoter classifyCardState: unrecognized predicate → unsupported", () => {
    const r = evaluateCandidate("tasks/unk.json", promoterCard("unk", [
        "trigger:foo_bar(some-arg)",
    ]), "v0.1.0", new Set(["fileA.go"]));
    assert.equal(r.state, "unsupported");
    assert.equal(r.met, false);
    assert.equal(r.details[0].note, "unknown-predicate");
    assert.equal(r.details[0].parseState, "unsupported");
});

test("promoter classifyCardState: single malformed-arg predicate → unsupported (detail keeps malformed-predicate)", () => {
    // A single `||`-joined trigger is a recognized predicate with a bad arg.
    // It is not a compound, so the card-level state is `unsupported`; the
    // per-member detail still surfaces `malformed-predicate` (pinned by the Go
    // promoter-mode test TestCheckDefer_PromoterMode_MalformedOrJoinTrigger).
    const r = evaluateCandidate("tasks/malformed.json", promoterCard("malformed", [
        "trigger:path_touched(fileA.go)||path_touched(fileB.go)",
    ]), "v0.1.0", new Set(["fileA.go"]));
    assert.equal(r.state, "unsupported");
    assert.equal(r.met, false);
    assert.equal(r.details[0].note, "malformed-predicate");
    assert.equal(r.details[0].parseState, "malformed");
});

test("promoter classifyCardState: bare single `|` pseudo-OR arg → unsupported (malformed-predicate)", () => {
    // A bare-single `|` join (the pseudo-OR `path_touched(a|b|c)`) is a
    // recognized predicate whose greedy-captured arg still carries the
    // predicate-structural `|`. Without the isMalformedArg guard extension to
    // a bare `|`, the greedy `(.+)` in the regex would swallow `fileA.go|fileB.go`
    // as ONE literal path operand, the card would silently park as
    // valid-waiting (not-touched-since-ref), and the malformed grammar would
    // never surface. The guard now rejects the bare `|` so the card is visibly
    // flagged malformed-predicate, forcing conversion to a legal `any(...)`.
    const r = evaluateCandidate("tasks/bare-pipe.json", promoterCard("bare-pipe", [
        "trigger:path_touched(fileA.go|fileB.go|fileC.go)",
    ]), "v0.1.0", new Set(["fileA.go"]));
    assert.equal(r.state, "unsupported");
    assert.equal(r.met, false);
    assert.equal(r.details[0].note, "malformed-predicate");
    assert.equal(r.details[0].parseState, "malformed");
});

test("promoter classifyCardState: glob path_touched → cold-glob", () => {
    // A glob operand can never precisely match (exact Set.has lookup), so it
    // is surfaced cold-glob rather than silently parked as valid-waiting.
    const rGlob = evaluateCandidate("tasks/glob.json", promoterCard("glob", [
        "trigger:path_touched(src/*)",
    ]), "v0.1.0", new Set(["src/auth/login.go"]));
    assert.equal(rGlob.state, "cold-glob");
    assert.equal(rGlob.met, false);

    // A directory operand (trailing slash) is cold-glob too.
    const rDir = evaluateCandidate("tasks/dir.json", promoterCard("dir", [
        "trigger:path_touched(src/)",
    ]), "v0.1.0", new Set(["src/auth/login.go"]));
    assert.equal(rDir.state, "cold-glob");
    assert.equal(rDir.met, false);
});

test("promoter false-READY refusal: any() compound with an unparseable member is NOT READY even when a member fires", () => {
    // DEFECT: under the old reduction `met = details.some(d => d.met)`, this
    // card reported READY because path_touched(fileA.go) is met and the
    // garbage_pred(x) member was silently dropped (parsePredicate → null →
    // met:false, ignored by .some()). The promoter would then apply the DoR to
    // a card whose trigger grammar is broken. The fix refuses READY: the card
    // is malformed-compound, met=false.
    const r = evaluateCandidate("tasks/false-ready.json", promoterCard("false-ready", [
        "trigger:any(path_touched(fileA.go), garbage_pred(x))",
    ]), "v0.1.0", new Set(["fileA.go"]));
    assert.equal(r.state, "malformed-compound");
    assert.equal(r.met, false, "malformed-compound must NOT surface READY (false-READY refusal)");
    // The firing member is still reflected in its detail (the compound IS
    // met-able); only the card-level READY is refused.
    const fired = r.details.find((d) => d.trigger === "path_touched(fileA.go)");
    const garbage = r.details.find((d) => d.trigger === "garbage_pred(x)");
    assert.equal(fired.met, true);
    assert.equal(fired.parseState, "recognized");
    assert.equal(garbage.met, false);
    assert.equal(garbage.parseState, "unsupported");
});

test("promoter false-READY refusal: multi-line all() compound with an unparseable member → malformed-compound", () => {
    // The AND form (multiple `trigger:` lines, mode "all") is also a compound.
    // A malformed member here does not produce false-READY (AND already
    // requires all members), but it MUST still be surfaced malformed-compound
    // (not silently valid-waiting) so the broken grammar is visible.
    const r = evaluateCandidate("tasks/all-malformed.json", promoterCard("all-malformed", [
        "trigger:path_touched(fileA.go)",
        "trigger:foo_bar(x)",
    ]), "v0.1.0", new Set(["fileA.go"]));
    assert.equal(r.state, "malformed-compound");
    assert.equal(r.met, false);
    assert.equal(r.mode, "all");
});

test("promoter regression: well-formed any() over a firing member stays valid-fired (no over-rejection)", () => {
    // The false-READY fix must not over-reject a clean compound. Two
    // recognized path_touched members, one firing → valid-fired → READY.
    // (Pinned end-to-end by the Go test TestCheckDefer_PromoterMode_MalformedOrJoinTrigger
    // line `[READY] defer-any`; this is the unit-level witness.)
    const r = evaluateCandidate("tasks/any-clean.json", promoterCard("any-clean", [
        "trigger:any(path_touched(fileA.go),path_touched(fileB.go))",
    ]), "v0.1.0", new Set(["fileA.go"]));
    assert.equal(r.state, "valid-fired");
    assert.equal(r.met, true);
    assert.equal(r.mode, "any");
    const b = r.details.find((d) => d.trigger === "path_touched(fileB.go)");
    assert.equal(b.met, false);
    assert.equal(b.note, "not-touched-since-ref");
});

test("promoter regression: well-formed any() with no member firing → valid-waiting (not cold-glob)", () => {
    const r = evaluateCandidate("tasks/any-waiting.json", promoterCard("any-waiting", [
        "trigger:any(path_touched(fileA.go),path_touched(fileB.go))",
    ]), "v0.1.0", new Set(["other.go"]));
    assert.equal(r.state, "valid-waiting");
    assert.equal(r.met, false);
});

test("promoter classifyCardState: precise + glob mix that does not fire → valid-waiting (precise member governs)", () => {
    // A precise path_touched that is waiting + an incidental glob: the precise
    // target is the real watch, so this is valid-waiting, NOT cold-glob.
    const r = evaluateCandidate("tasks/mix.json", promoterCard("mix", [
        "trigger:any(path_touched(fileA.go), path_touched(docs/*))",
    ]), "v0.1.0", new Set(["other.go"]));
    assert.equal(r.state, "valid-waiting");
    assert.equal(r.met, false);
});

test("promoter classifyCardState: glob path_touched + recognized non-path (after_tag absent) → valid-waiting (non-path arm governs, NOT cold-glob)", () => {
    // defer-032 regression. A mixed compound
    // `any(path_touched(docs/*), after_tag(<absent-tag>))`: the path_touched arm
    // is a glob (can never precisely match via exact Set.has), and the after_tag
    // arm is recognized but unmet because the tag does not exist in the repo
    // (after_tag uses live `git rev-parse --verify refs/tags/<tag>`). The
    // after_tag arm is a legitimate future-firing condition, so the card is NOT
    // cold-glob — it stays valid-waiting. Pre-fix the cold-glob branch fired
    // purely because no precise path_touched member existed, silently collapsing
    // the after_tag future-watch into dead-on-arrival.
    const r = evaluateCandidate("tasks/glob-aftertag.json", promoterCard("glob-aftertag", [
        "trigger:any(path_touched(docs/*), after_tag(defer-032-absent-9f3c2a1b))",
    ]), "v0.1.0", new Set(["docs/index.md"]));
    assert.equal(r.state, "valid-waiting", "glob + unmet after_tag must NOT be cold-glob");
    assert.equal(r.met, false);
    // The glob arm is recognized, unmet (no file is literally named docs/*),
    // and flagged path_touched.
    const glob = r.details.find((d) => d.trigger === "path_touched(docs/*)");
    assert.equal(glob.met, false);
    assert.equal(glob.parseState, "recognized");
    assert.equal(glob.kind, "path_touched");
    // The after_tag arm is recognized, unmet (tag absent), note tag-missing.
    const aftertag = r.details.find((d) => d.trigger === "after_tag(defer-032-absent-9f3c2a1b)");
    assert.equal(aftertag.met, false);
    assert.equal(aftertag.parseState, "recognized");
    assert.equal(aftertag.kind, "after_tag");
    assert.equal(aftertag.note, "tag-missing");
});

test("promoter classifyCardState unit: empty items → no-machine-trigger regardless of details", () => {
    assert.equal(classifyCardState([], "all", []), "no-machine-trigger");
    assert.equal(classifyCardState([], "any", []), "no-machine-trigger");
});

// ---------------------------------------------------------------------------
// LIFECYCLE DISPOSITION — completed/cancelled re-fire must NOT pollute READY.
//
// DEFECT: classifyCardState derived each card's state purely from trigger
// predicates and NEVER consulted the card's lifecycle `status`, so a
// `completed`/`cancelled` card whose watched path was re-touched (by its own
// fix) re-fired forever as actionable READY, polluting the promotable set
// (9/14 "READY" in a post-phase2 run were completed re-fires).
//
// The fix splits the predicate truth from the promotable-READY REPORTING:
//   - `state` (six-state predicate logic in classifyCardState) is UNCHANGED —
//     a completed card whose trigger fires is still `valid-fired` (the re-fire
//     signal is preserved).
//   - `met` (predicate-READY) is UNCHANGED — still true for valid-fired.
//   - `lifecycle` (NEW) = "open" | "disposed" (completed/cancelled → disposed).
//   - `actionable` (NEW) = met && lifecycle open — the promotable-READY signal
//     the promoter's actionable count uses. A disposed re-fire is actionable=false.
//
// evaluateCandidate takes `changedPaths` as an injected Set, so these cases are
// deterministic and do not touch git.
// ---------------------------------------------------------------------------

test("lifecycle: completed card with a FIRED trigger is valid-fired (predicate unchanged) but NOT actionable (re-fire)", () => {
    // The watched path IS in the diff, so the predicate fires (valid-fired).
    const r = evaluateCandidate("tasks/done.json", promoterCard("done", [
        "source:review-defer",
        "trigger:path_touched(fileA.go)",
        "studied:2026-04-30",
    ], "completed"), "v0.1.0", new Set(["fileA.go"]));
    // Predicate truth preserved (the re-fire regression signal is NOT hidden).
    assert.equal(r.state, "valid-fired", "predicate state must stay valid-fired (evaluation unchanged)");
    assert.equal(r.met, true, "predicate-READY (met) must stay true so the re-fire is still visible");
    // But it is NOT actionable READY — it is already disposed.
    assert.equal(r.lifecycle, "disposed");
    assert.equal(r.actionable, false, "a completed card must NOT be actionable READY even when its trigger fires");
});

test("lifecycle: cancelled card with a FIRED trigger is NOT actionable (re-fire)", () => {
    const r = evaluateCandidate("tasks/cancelled.json", promoterCard("cancelled", [
        "trigger:path_touched(fileA.go)",
    ], "cancelled"), "v0.1.0", new Set(["fileA.go"]));
    assert.equal(r.state, "valid-fired");
    assert.equal(r.met, true);
    assert.equal(r.lifecycle, "disposed");
    assert.equal(r.actionable, false);
});

test("lifecycle: staged card with a FIRED trigger is NOT actionable (re-fire) — closed for recurrence like completed/cancelled", () => {
    // Staged is closed for promotion/recurrence: it mirrors PREP_CLOSED_STATUSES
    // (release-prep) and the Go-side closedStatuses (claim.go CardIsClosed/
    // StatusIsClosed + the release-gate closed set {completed, cancelled,
    // staged}). A staged card (correction queued for the next release) whose
    // trigger fires is a regression signal, NOT fresh actionable READY. Pre-fix
    // the promoter disposed set held only {completed, cancelled} and missed
    // staged → a fired staged card rendered [READY].
    const r = evaluateCandidate("tasks/staged.json", promoterCard("staged", [
        "trigger:path_touched(fileA.go)",
    ], "staged"), "v0.1.0", new Set(["fileA.go"]));
    assert.equal(r.state, "valid-fired", "predicate state must stay valid-fired (evaluation unchanged)");
    assert.equal(r.met, true, "predicate-READY (met) must stay true so the re-fire is still visible");
    assert.equal(r.lifecycle, "disposed", "staged must be lifecycle disposed (closed for recurrence)");
    assert.equal(r.actionable, false, "a staged card must NOT be actionable READY even when its trigger fires");
});

test("lifecycle: completed card status is case-insensitive and trimmed (Completed / Cancelled )", () => {
    const rUpper = evaluateCandidate("tasks/done-u.json", promoterCard("done-u", [
        "trigger:path_touched(fileA.go)",
    ], "Completed"), "v0.1.0", new Set(["fileA.go"]));
    assert.equal(rUpper.lifecycle, "disposed");
    assert.equal(rUpper.actionable, false);

    const rPadded = evaluateCandidate("tasks/cancelled-p.json", promoterCard("cancelled-p", [
        "trigger:path_touched(fileA.go)",
    ], " cancelled "), "v0.1.0", new Set(["fileA.go"]));
    assert.equal(rPadded.lifecycle, "disposed");
    assert.equal(rPadded.actionable, false);
});

test("lifecycle: draft/ready/working cards with a FIRED trigger stay actionable READY (no over-rejection)", () => {
    // The fix must not over-reject a genuinely-open card. draft/ready/working
    // are all promotable lifecycle states and must remain actionable READY when
    // their trigger fires.
    for (const status of ["draft", "ready", "working", "reported", "blocked"]) {
        const r = evaluateCandidate(`tasks/${status}.json`, promoterCard(status, [
            "trigger:path_touched(fileA.go)",
        ], status), "v0.1.0", new Set(["fileA.go"]));
        assert.equal(r.state, "valid-fired", `${status} must stay valid-fired`);
        assert.equal(r.met, true, `${status} must stay predicate-READY`);
        assert.equal(r.lifecycle, "open", `${status} must be lifecycle open`);
        assert.equal(r.actionable, true, `${status} must be actionable READY (not over-rejected)`);
    }
});

test("lifecycle: completed card with a NOT-fired trigger is valid-waiting + disposed (not a re-fire)", () => {
    // A disposed card whose trigger has NOT fired is just disposed+waiting — it
    // is not a re-fire (no watched path re-touched). It is still not actionable.
    const r = evaluateCandidate("tasks/done-waiting.json", promoterCard("done-waiting", [
        "trigger:path_touched(fileA.go)",
    ], "completed"), "v0.1.0", new Set(["other.go"]));
    assert.equal(r.state, "valid-waiting");
    assert.equal(r.met, false);
    assert.equal(r.lifecycle, "disposed");
    assert.equal(r.actionable, false);
});

test("lifecycle: no-status card defaults to lifecycle open (backward compatible)", () => {
    // A card that carries NO status field (legacy / pre-status shape) must
    // behave exactly as before: lifecycle open, actionable when fired.
    const r = evaluateCandidate("tasks/nostatus.json", promoterCard("nostatus", [
        "trigger:path_touched(fileA.go)",
    ]), "v0.1.0", new Set(["fileA.go"]));
    assert.equal(r.state, "valid-fired");
    assert.equal(r.lifecycle, "open");
    assert.equal(r.actionable, true);
});

test("lifecycle: no-trigger completed card carries lifecycle + actionable=false on the early return", () => {
    // The no-trigger early-return path must also surface lifecycle/actionable
    // so the report shape is consistent across all states.
    const r = evaluateCandidate("tasks/done-notrigger.json", promoterCard("done-notrigger", [
        "source:review-defer",
        "studied:2026-04-30",
    ], "completed"), "v0.1.0", new Set(["fileA.go"]));
    assert.equal(r.state, "no-machine-trigger");
    assert.equal(r.lifecycle, "disposed");
    assert.equal(r.actionable, false);
});

// ---------------------------------------------------------------------------
// END-TO-END promoter subprocess: a completed card re-fires as [RE-FIRE], is
// absent from [READY], and the actionable count excludes it. Mirrors the Go
// setupReleaseEvalRepo pattern (hermetic scratch git repo) so the crux is
// observed at the OUTCOME layer (rendered stdout), not just the report object.
// ---------------------------------------------------------------------------

// Build a hermetic scratch git repo with a prior tag and a post-tag change to
// fileA.go (so path_touched(fileA.go) fires), and copy the TEMPLATE script to
// <dir>/.opencode/scripts/ so its __dirname-based repoRoot() resolves to dir.
// The tasks dir holds one completed card, one staged card, and one open draft
// card, all watching fileA.go. Shared by the promoter end-to-end test and the
// invocation-contract tests (which need a repo where a VALID run succeeds, to
// contrast with the refused invocations).
function buildPromoterScratch() {
    const dir = mkdtempSync(join(tmpdir(), "cdt-promoter-"));
    const scriptCopy = join(dir, ".opencode", "scripts", "check-defer-triggers.mjs");
    mkdirSync(join(dir, ".opencode", "scripts"), { recursive: true });
    writeFileSync(scriptCopy, readFileSync(SCRIPT, "utf8"));

    const tasksDir = join(dir, "tasks");
    mkdirSync(tasksDir, { recursive: true });
    // A completed card whose watched path (fileA.go) re-fires in the diff.
    writeFileSync(join(tasksDir, "done-refire.json"), JSON.stringify({
        schema_version: 1,
        task_id: "done-refire",
        status: "completed",
        owner_notes: ["source:review-defer", "trigger:path_touched(fileA.go)", "studied:2026-04-30"],
    }));
    // A STAGED card whose watched path (fileA.go) re-fires. Staged is closed
    // for recurrence (mirrors PREP_CLOSED_STATUSES + the Go-side closedStatuses),
    // so it must re-fire as [RE-FIRE] too — NOT [READY]. Pre-fix the promoter
    // disposed set held only {completed, cancelled} and a fired staged card
    // rendered [READY], conflating trigger-fired with promotion-work-remains.
    writeFileSync(join(tasksDir, "staged-refire.json"), JSON.stringify({
        schema_version: 1,
        task_id: "staged-refire",
        status: "staged",
        owner_notes: ["source:review-defer", "trigger:path_touched(fileA.go)", "studied:2026-08-08"],
    }));
    // An open (draft) card that also fires, to prove READY still works alongside.
    writeFileSync(join(tasksDir, "draft-fire.json"), JSON.stringify({
        schema_version: 1,
        task_id: "draft-fire",
        status: "draft",
        owner_notes: ["source:review-defer", "trigger:path_touched(fileA.go)", "studied:2026-04-30"],
    }));

    const git = (args) => spawnSync("git", ["-C", dir, ...args], { encoding: "utf8" });
    git(["init", "-q"]);
    git(["config", "user.email", "t@t"]);
    git(["config", "user.name", "t"]);
    git(["config", "commit.gpgsign", "false"]);
    writeFileSync(join(dir, "fileA.go"), "package main\n");
    git(["add", "-A"]);
    git(["commit", "-q", "-m", "initial"]);
    git(["tag", "v0.1.0"]);
    writeFileSync(join(dir, "fileA.go"), "package main\n// changed in arc\n");
    git(["add", "-A"]);
    git(["commit", "-q", "-m", "changes for release"]);

    return { dir, scriptCopy, tasksDir };
}

// Run the scratch copy of the script exactly as a user would (`node <script>
// <args>` from the repo root) and return what they would see. The CLI entry
// guard means importing the module does NOT auto-run main(), so every
// observation below is the real command's stdout / stderr / exit status.
function runScratchScript(scratch, args) {
    const res = spawnSync("node", [scratch.scriptCopy, ...args], {
        encoding: "utf8",
        cwd: scratch.dir,
    });
    if (res.error) throw res.error;
    return { stdout: res.stdout, stderr: res.stderr, status: res.status };
}

function runPromoterWithDisposedRefireCards() {
    const scratch = buildPromoterScratch();
    // The completed + staged cards are both disposition-satisfied (closed for
    // recurrence) and must re-fire as [RE-FIRE], while the open draft card
    // fires as [READY].
    return runScratchScript(scratch, ["--tasks", scratch.tasksDir, "--since", "v0.1.0"]);
}

test("promoter e2e: completed + staged cards re-fire as [RE-FIRE] (NOT [READY]) and are excluded from the actionable count", () => {
    const { stdout, status, stderr } = runPromoterWithDisposedRefireCards();
    assert.equal(status, 0, `promoter must exit 0 (never blocking); stderr: ${stderr}`);
    // The completed card is surfaced under the distinct RE-FIRE category.
    assert.ok(stdout.includes("[RE-FIRE] done-refire"), `completed re-fire must render [RE-FIRE]; got:\n${stdout}`);
    // The staged card is ALSO surfaced as [RE-FIRE] (closed for recurrence,
    // mirroring PREP_CLOSED_STATUSES + the Go-side closedStatuses). Pre-fix it
    // rendered [READY] because the promoter disposed set held only
    // {completed, cancelled} and missed staged.
    assert.ok(stdout.includes("[RE-FIRE] staged-refire"), `staged re-fire must render [RE-FIRE]; got:\n${stdout}`);
    // And neither must appear under [READY] (the defect: staged used to).
    assert.ok(!stdout.includes("[READY] done-refire"), `completed card must NOT render [READY]; got:\n${stdout}`);
    assert.ok(!stdout.includes("[READY] staged-refire"), `staged card must NOT render [READY] (defect regressed); got:\n${stdout}`);
    // The open draft card still renders [READY] alongside (no over-rejection).
    assert.ok(stdout.includes("[READY] draft-fire"), `open draft card must still render [READY]; got:\n${stdout}`);
    // The actionable count excludes BOTH disposed re-fires: 1 actionable READY
    // (draft-fire) out of 3 candidates. staged does not increase the actionable
    // count.
    assert.ok(stdout.includes("1/3 candidate(s) are actionable READY"), `actionable count must exclude both disposed re-fires; got:\n${stdout}`);
    // The separate disposed re-fire summary line surfaces the regression signal,
    // and staged DOES increase the re-fire count: 2 (done-refire + staged-refire).
    assert.ok(stdout.includes("Disposed re-fires"), `the re-fire summary line must preserve the regression signal; got:\n${stdout}`);
    assert.ok(stdout.includes(": 2\n"), `re-fire count must be 2 (completed + staged); got:\n${stdout}`);
});

// ---------------------------------------------------------------------------
// INVOCATION CONTRACT — invalid invocations are usage errors.
//
// The contract (printed by --help; see the script header):
//   - every option takes exactly one value: `--name value` or `--name=value`;
//     a missing, empty, or option-shaped separate value is an error
//   - every option may be given at most once (the first occurrence is kept)
//   - --commit, --release-version and --override-confirmed-version are
//     release-only, judged against the FINAL --mode wherever it appears
//   - an unknown option, a positional argument, or an unknown --mode value
//     is an error
//   - --help / -h is the only valueless, repeatable flag; it wins only when
//     every other argument is valid
// A violation is reported BEFORE anything is evaluated: the usage line plus
// one `check-defer-triggers: usage error: …` line per problem on STDERR,
// nothing on stdout, exit 64 (USAGE_EXIT). 64 is outside the result-code
// space (0 advisory/clear, 1 blocker or missing dispositions, 2 evaluator
// error), so a refused invocation can never be read as an evaluation result.
//
// Two layers, both required:
//   1. parseCliArgs (pure): the rule table, case by case.
//   2. the real command: stdout / stderr / exit status as a user sees them.
// ---------------------------------------------------------------------------

const VALUE_OPTIONS = ["--since", "--tasks", "--mode", "--release-version", "--override-confirmed-version", "--commit"];
// option name → key in the `options` object parseCliArgs returns.
const OPTION_KEYS = {
    "--since": "since",
    "--tasks": "tasksDir",
    "--mode": "mode",
    "--release-version": "releaseVersion",
    "--override-confirmed-version": "overrideConfirmedVersion",
    "--commit": "commit",
};
const FULL_SHA = "0123456789abcdef0123456789abcdef01234567";
const USAGE_LINE = "usage: check-defer-triggers.mjs [--mode promoter|release|release-prep] [--tasks <dir>]";
const NOTHING_EVALUATED_LINE =
    "check-defer-triggers: nothing was evaluated; run with --help for the full usage text.";

test("parseCliArgs: space and equals forms populate the same options; no arguments means promoter mode", () => {
    const forms = [
        ["--since", "v0.1.0", "--tasks", "tasks"],
        ["--since=v0.1.0", "--tasks=tasks"],
        ["--since=v0.1.0", "--tasks", "tasks"],
        ["--tasks", "tasks", "--since=v0.1.0"],
    ];
    for (const args of forms) {
        const r = parseCliArgs(args);
        assert.deepEqual(r.errors, [], `valid invocation must carry no error: ${JSON.stringify(args)}`);
        assert.equal(r.help, false);
        assert.equal(r.mode, "promoter");
        assert.equal(r.options.since, "v0.1.0", `space and equals forms must be equivalent: ${JSON.stringify(args)}`);
        assert.equal(r.options.tasksDir, "tasks", `space and equals forms must be equivalent: ${JSON.stringify(args)}`);
        for (const key of ["mode", "releaseVersion", "overrideConfirmedVersion", "commit"]) {
            assert.equal(r.options[key], null, `${key} must stay unset: ${JSON.stringify(args)}`);
        }
    }
    const none = parseCliArgs([]);
    assert.deepEqual(none.errors, []);
    assert.equal(none.help, false);
    assert.equal(none.mode, "promoter");
    assert.equal(Object.values(none.options).every((v) => v === null), true, "no arguments must leave every option unset");
});

test("parseCliArgs: release-only options are judged against the final mode, wherever --mode appears", () => {
    // Valid: every release-only option, before and after --mode.
    const valid = [
        ["--release-version", "v9.9.9", "--commit", FULL_SHA, "--mode=release"],
        ["--commit", FULL_SHA, "--override-confirmed-version=v9.9.9", "--mode=release"],
        ["--mode=release", "--release-version=v9.9.9", "--override-confirmed-version", "v9.9.9", "--commit=" + FULL_SHA],
    ];
    for (const args of valid) {
        const r = parseCliArgs(args);
        assert.deepEqual(r.errors, [], `release mode must accept its own options: ${JSON.stringify(args)}`);
        assert.equal(r.mode, "release");
    }
    assert.equal(parseCliArgs(valid[0]).options.releaseVersion, "v9.9.9");
    assert.equal(parseCliArgs(valid[0]).options.commit, FULL_SHA);
    assert.equal(parseCliArgs(valid[1]).options.overrideConfirmedVersion, "v9.9.9");

    // Invalid: the same options outside release mode (default, explicit
    // promoter, release-prep).
    const outside = [
        [["--release-version", "v9.9.9"], "--release-version", "promoter"],
        [["--commit=" + FULL_SHA], "--commit", "promoter"],
        [["--override-confirmed-version", "v9.9.9", "--mode=promoter"], "--override-confirmed-version", "promoter"],
        [["--mode=release-prep", "--release-version", "v9.9.9"], "--release-version", "release-prep"],
    ];
    for (const [args, name, mode] of outside) {
        const r = parseCliArgs(args);
        assert.equal(r.errors.length, 1, `exactly one problem expected: ${JSON.stringify(args)} → ${JSON.stringify(r.errors)}`);
        assert.equal(
            r.errors[0],
            `${name} is release-only (valid with --mode=release only; this invocation is in ${mode} mode)`,
            `wrong diagnostic for ${JSON.stringify(args)}`,
        );
    }
});

test("parseCliArgs: a missing, empty, or option-shaped value is a usage error for every option", () => {
    for (const name of VALUE_OPTIONS) {
        // Missing: nothing follows the option.
        const missing = parseCliArgs([name]);
        assert.equal(missing.errors.length, 1, `${name} without a value must report exactly one problem: ${JSON.stringify(missing.errors)}`);
        assert.equal(missing.errors[0], `${name} requires a value (nothing follows it)`);
        // Empty: the equals form with nothing after `=`.
        const empty = parseCliArgs([`${name}=`]);
        assert.equal(empty.errors.length, 1, `${name}= with an empty value must report exactly one problem: ${JSON.stringify(empty.errors)}`);
        assert.equal(empty.errors[0], `${name} requires a non-empty value`);
        // An empty or missing value never populates the option.
        assert.equal(missing.options[OPTION_KEYS[name]], null, `${name} without a value must stay unset`);
        assert.equal(empty.options[OPTION_KEYS[name]], null, `${name}= with an empty value must stay unset`);
    }

    // A flag followed by a flag: the next flag is NOT swallowed as a value. It
    // is parsed on its own iteration — including taking ITS OWN value.
    const swallowed = parseCliArgs(["--since", "--mode", "release"]);
    assert.deepEqual(swallowed.errors, [
        "--since requires a value (got '--mode', which looks like an option; write --since=<value> for a value that starts with '-')",
    ]);
    assert.equal(swallowed.options.since, null, "a flag-shaped token must not become the value of the preceding option");
    assert.equal(swallowed.options.mode, "release", "the flag-shaped token is parsed on its own, with its own value");

    // The option-shaped token without a value of its own yields two problems.
    assert.deepEqual(parseCliArgs(["--since", "--bogus", "release"]).errors, [
        "--since requires a value (got '--bogus', which looks like an option; write --since=<value> for a value that starts with '-')",
        "unknown option '--bogus'",
        "unexpected argument 'release'",
    ]);

    // A value that legitimately starts with `-` must use the equals form.
    assert.deepEqual(parseCliArgs(["--since=-x"]).errors, []);
    assert.equal(parseCliArgs(["--since=-x"]).options.since, "-x");
    const dash = parseCliArgs(["--since", "-x"]);
    assert.equal(dash.errors[0], "--since requires a value (got '-x', which looks like an option; write --since=<value> for a value that starts with '-')");
    assert.equal(dash.errors[1], "unknown option '-x'");
});

test("parseCliArgs: an unknown option, a positional argument, and an unknown mode are usage errors", () => {
    for (const [args, message] of [
        [["--bogus"], "unknown option '--bogus'"],
        [["--bogus=1"], "unknown option '--bogus'"],
        [["-x"], "unknown option '-x'"],
    ]) {
        const r = parseCliArgs(args);
        assert.deepEqual(r.errors, [message], `wrong diagnostic for ${JSON.stringify(args)}`);
    }
    for (const [args, token] of [
        [["release"], "release"],
        [["--tasks", "t", "extra"], "extra"],
    ]) {
        const r = parseCliArgs(args);
        assert.deepEqual(r.errors, [`unexpected argument '${token}'`], `wrong diagnostic for ${JSON.stringify(args)}`);
    }
    for (const value of ["Release", "RELASE", "release ", " promote", "production"]) {
        const r = parseCliArgs([`--mode=${value}`]);
        assert.deepEqual(
            r.errors,
            [`unknown --mode '${value}' (expected promoter, release or release-prep)`],
            `mode values are exact: ${JSON.stringify(value)}`,
        );
    }
    // An unknown mode is reported once, with both forms.
    assert.deepEqual(parseCliArgs(["--mode", "bogus"]).errors, [
        "unknown --mode 'bogus' (expected promoter, release or release-prep)",
    ]);
    // An unknown mode is NOT also second-guessed as a release-only mismatch:
    // the mode itself is the problem.
    assert.deepEqual(parseCliArgs(["--mode=bogus", "--commit", FULL_SHA]).errors, [
        "unknown --mode 'bogus' (expected promoter, release or release-prep)",
    ]);
    // A missing --mode value leaves the intended mode unknown: the release-only
    // judgment is withheld (the invocation is refused on the missing value).
    assert.deepEqual(parseCliArgs(["--mode", "--release-version", "v9.9.9"]).errors, [
        "--mode requires a value (got '--release-version', which looks like an option; write --mode=<value> for a value that starts with '-')",
    ]);
});

test("parseCliArgs: each option may be given at most once; the first occurrence is kept", () => {
    const different = parseCliArgs(["--since", "a", "--since", "b"]);
    assert.equal(different.errors.length, 1, `a repeated option is one problem: ${JSON.stringify(different.errors)}`);
    assert.equal(different.errors[0], "--since may be given at most once (already given as 'a')");
    assert.equal(different.options.since, "a", "the FIRST occurrence is kept");

    // Repeating the same value is still an error: the policy does not guess
    // whether the repeat was intentional.
    const same = parseCliArgs(["--since=a", "--since=a"]);
    assert.deepEqual(same.errors, ["--since may be given at most once (already given as 'a')"]);
    assert.equal(same.options.since, "a");

    // Mixed forms are one option.
    const mixed = parseCliArgs(["--since=a", "--since", "b"]);
    assert.deepEqual(mixed.errors, ["--since may be given at most once (already given as 'a')"]);
    assert.equal(mixed.options.since, "a");

    const mode = parseCliArgs(["--mode=release", "--mode=promoter"]);
    assert.deepEqual(mode.errors, ["--mode may be given at most once (already given as 'release')"]);
    assert.equal(mode.mode, "release");

    // The repeated option's value is consumed, so the token after it is not
    // mistaken for a positional argument.
    const consumed = parseCliArgs(["--since", "a", "--since", "b", "--tasks", "t"]);
    assert.deepEqual(consumed.errors, ["--since may be given at most once (already given as 'a')"]);
    assert.equal(consumed.options.tasksDir, "t");
});

test("parseCliArgs: --help is the only valueless, repeatable flag; an invalid argument still wins", () => {
    for (const args of [["--help"], ["-h"], ["--help", "--help"], ["--tasks", "t", "--help"], ["--help", "--mode=release"]]) {
        const r = parseCliArgs(args);
        assert.equal(r.help, true, `--help must be recognised: ${JSON.stringify(args)}`);
        assert.deepEqual(r.errors, [], `otherwise-valid arguments must stay valid: ${JSON.stringify(args)}`);
    }
    assert.equal(parseCliArgs([]).help, false);

    const withUnknown = parseCliArgs(["--help", "--bogus"]);
    assert.equal(withUnknown.help, true);
    assert.deepEqual(withUnknown.errors, ["unknown option '--bogus'"], "an invalid argument is still reported alongside --help");

    assert.deepEqual(parseCliArgs(["--help=1"]).errors, ["--help takes no value"]);
});

test("parseCliArgs: a bare token named after an Object.prototype member is a positional argument, never an option", () => {
    // The option table is a plain object, so a lookup by name also answers to
    // inherited members (toString, constructor, __proto__, …). Recognition must
    // rest on the declared option names only: otherwise `toString x` would be
    // accepted as an option pair and the invocation would reach the evaluator.
    const inherited = [
        "toString",
        "toLocaleString",
        "valueOf",
        "constructor",
        "hasOwnProperty",
        "isPrototypeOf",
        "propertyIsEnumerable",
        "__proto__",
        "__defineGetter__",
    ];
    for (const name of inherited) {
        const pair = parseCliArgs([name, "x"]);
        assert.deepEqual(pair.errors, [`unexpected argument '${name}'`, "unexpected argument 'x'"], `${name} must not be recognised as an option`);
        assert.equal(pair.help, false, name);
        assert.equal(pair.mode, "promoter", name);
        assert.deepEqual(
            Object.keys(pair.options).sort(),
            Object.values(OPTION_KEYS).sort(),
            `${name} must not add an option key`,
        );
        assert.equal(Object.values(pair.options).every((v) => v === null), true, `${name} must not populate any option`);

        // Alone it is a positional argument too — not "an option missing its
        // value", which would suggest the name is meaningful.
        const alone = parseCliArgs([name]);
        assert.deepEqual(alone.errors, [`unexpected argument '${name}'`], `${name} alone`);
    }
    // The option-shaped spelling of the same name stays an unknown option.
    for (const name of inherited) {
        assert.deepEqual(parseCliArgs([`--${name}`, "x"]).errors, [`unknown option '--${name}'`, "unexpected argument 'x'"], `--${name}`);
    }
});

// Every refused invocation, observed on the real command. `messages` is the
// exact list of `usage error:` lines, in the order the parser reports them:
// token problems in command-line order, then the mode-level problems (unknown
// mode, then release-only options in their fixed table order).
const USAGE_ERROR_CASES = [
    { name: "unknown --mode", args: ["--mode=bogus"], messages: ["unknown --mode 'bogus' (expected promoter, release or release-prep)"] },
    { name: "unknown --mode (space form)", args: ["--mode", "bogus"], messages: ["unknown --mode 'bogus' (expected promoter, release or release-prep)"] },
    { name: "unknown option", args: ["--bogus"], messages: ["unknown option '--bogus'"] },
    { name: "unknown option (equals form)", args: ["--bogus=1"], messages: ["unknown option '--bogus'"] },
    { name: "positional argument", args: ["extra"], messages: ["unexpected argument 'extra'"] },
    { name: "release-only option in the default (promoter) mode", args: ["--release-version", "v9.9.9"], messages: ["--release-version is release-only (valid with --mode=release only; this invocation is in promoter mode)"] },
    { name: "release-only --commit in the default (promoter) mode", args: ["--commit", FULL_SHA], messages: [`--commit is release-only (valid with --mode=release only; this invocation is in promoter mode)`] },
    { name: "release-only option in release-prep mode", args: ["--mode=release-prep", "--override-confirmed-version", "v9.9.9"], messages: ["--override-confirmed-version is release-only (valid with --mode=release only; this invocation is in release-prep mode)"] },
    { name: "missing value (nothing follows)", args: ["--since"], messages: ["--since requires a value (nothing follows it)"] },
    { name: "missing value, equals form", args: ["--tasks="], messages: ["--tasks requires a non-empty value"] },
    {
        // The flag-shaped token is NOT swallowed: `--mode` is parsed on its own
        // and takes `release` as ITS value. The missing --since value is the
        // one problem, and it is enough to refuse the invocation.
        name: "flag followed by a flag",
        args: ["--since", "--mode", "release"],
        messages: [
            "--since requires a value (got '--mode', which looks like an option; write --since=<value> for a value that starts with '-')",
        ],
    },
    {
        name: "flag followed by an unknown flag",
        args: ["--since", "--bogus", "release"],
        messages: [
            "--since requires a value (got '--bogus', which looks like an option; write --since=<value> for a value that starts with '-')",
            "unknown option '--bogus'",
            "unexpected argument 'release'",
        ],
    },
    { name: "repeated option", args: ["--tasks", "tasks", "--tasks", "tasks"], messages: ["--tasks may be given at most once (already given as 'tasks')"] },
    { name: "repeated option, same value", args: ["--since=v0.1.0", "--since=v0.1.0"], messages: ["--since may be given at most once (already given as 'v0.1.0')"] },
    { name: "--help does not excuse an invalid argument", args: ["--help", "--bogus"], messages: ["unknown option '--bogus'"] },
    {
        // A plain-object option table also answers to inherited member names;
        // recognition must rest on the declared names only, so these are
        // positional arguments like any other.
        name: "positional argument named after an Object.prototype member",
        args: ["toString", "x"],
        messages: ["unexpected argument 'toString'", "unexpected argument 'x'"],
    },
    { name: "positional __proto__", args: ["__proto__", "x"], messages: ["unexpected argument '__proto__'", "unexpected argument 'x'"] },
    {
        name: "every problem is reported: token problems in command-line order, then the mode-level ones",
        args: ["--bogus", "--release-version", "x", "--mode=release-prep", "extra"],
        messages: [
            "unknown option '--bogus'",
            "unexpected argument 'extra'",
            "--release-version is release-only (valid with --mode=release only; this invocation is in release-prep mode)",
        ],
    },
];

test("CLI: an invalid invocation is a usage error — nothing on stdout, the diagnostic on stderr, exit 64", () => {
    const scratch = buildPromoterScratch();
    for (const c of USAGE_ERROR_CASES) {
        const res = runScratchScript(scratch, c.args);
        const label = `${c.name}: ${JSON.stringify(c.args)}`;
        assert.equal(res.status, USAGE_EXIT, `${label}: exit status must be USAGE_EXIT (64)\nstdout:\n${res.stdout}\nstderr:\n${res.stderr}`);
        assert.equal(res.stdout, "", `${label}: a usage error must put nothing on stdout`);
        assert.equal(USAGE_EXIT, 64, "USAGE_EXIT is the sysexits EX_USAGE code, outside the result-code space");
        const lines = res.stderr.split("\n").filter((l) => l !== "");
        assert.equal(lines[0], USAGE_LINE, `${label}: stderr must start with the usage line`);
        assert.equal(lines[lines.length - 1], NOTHING_EVALUATED_LINE, `${label}: stderr must end with the nothing-evaluated line`);
        assert.deepEqual(
            lines.slice(1, -1),
            c.messages.map((m) => `check-defer-triggers: usage error: ${m}`),
            `${label}: one usage-error line per problem, in the documented order`,
        );
    }
});

// Before/after fingerprint of a directory tree: one sorted row per entry
// below the root (the root itself is not recorded). A directory records its
// path; a regular file records "<relative path>\0file\0<sha256 of its
// content>"; a symlink is not followed and records the link target text it
// stores. Equal fingerprints mean the tree holds the same directories and
// the same entry bytes afterwards (a same-size rewrite changes the hash). A
// write that is undone before the process exits is not observable here.
function listTree(root) {
    const rows = [];
    const digest = (bytes) => createHash("sha256").update(bytes).digest("hex");
    const walk = (dir, rel) => {
        for (const entry of readdirSync(dir, { withFileTypes: true })) {
            const abs = join(dir, entry.name);
            const relPath = rel === "" ? entry.name : `${rel}/${entry.name}`;
            if (entry.isDirectory()) {
                rows.push(`${relPath}/\0dir`);
                walk(abs, relPath);
            } else if (entry.isSymbolicLink()) {
                rows.push(`${relPath}\0symlink\0${digest(readlinkSync(abs))}`);
            } else {
                rows.push(`${relPath}\0file\0${digest(readFileSync(abs))}`);
            }
        }
    };
    walk(root, "");
    return rows.sort();
}

test("CLI: a refused invocation leaves no effect — nothing is written, and the same command with the mistake removed reports normally", () => {
    // Two separate properties. (1) A refused invocation leaves the scratch
    // tree it ran in unchanged: afterwards it holds the same directories and
    // the same file bytes — no capture directory, no report. The diagnostic
    // on stderr is its only output, for each of the five invocations below.
    // (2) The refusal does not poison the repo for the corrected invocation,
    // which produces the normal report.
    const scratch = buildPromoterScratch();
    const before = listTree(scratch.dir);
    assert.ok(before.length > 0, "the scratch tree must be non-empty for the fingerprint to mean anything");

    const refusedInvocations = [
        ["--tasks", scratch.tasksDir, "--since"],
        ["--mode=bogus"],
        ["--release-version", "v9.9.9"],
        ["toString", "x"],
        ["--tasks", scratch.tasksDir, "--tasks", scratch.tasksDir],
    ];
    for (const args of refusedInvocations) {
        const refused = runScratchScript(scratch, args);
        const label = JSON.stringify(args);
        assert.equal(refused.status, USAGE_EXIT, `${label}: exit status`);
        assert.equal(refused.stdout, "", `${label}: nothing on stdout`);
        const lines = refused.stderr.split("\n").filter((l) => l !== "");
        assert.equal(lines[0], USAGE_LINE, `${label}: stderr must start with the usage line\nstderr:\n${refused.stderr}`);
        assert.ok(lines.some((l) => l.startsWith("check-defer-triggers: usage error: ")), `${label}: stderr must carry at least one usage-error line\nstderr:\n${refused.stderr}`);
        assert.equal(lines[lines.length - 1], NOTHING_EVALUATED_LINE, `${label}: stderr must end with the nothing-evaluated line\nstderr:\n${refused.stderr}`);
        assert.deepEqual(
            listTree(scratch.dir),
            before,
            `${label}: a refused invocation must not create, remove or rewrite any entry (file or directory) under the scratch root`,
        );
    }

    const corrected = runScratchScript(scratch, ["--tasks", scratch.tasksDir, "--since", "v0.1.0"]);
    assert.equal(corrected.status, 0, `valid advisory run must exit 0; stderr: ${corrected.stderr}`);
    assert.ok(corrected.stdout.includes("[READY] draft-fire"), `the advisory report must still render; got:\n${corrected.stdout}`);
});

test("CLI: a valid advisory run is unchanged — exit 0, report on stdout, nothing on stderr, both forms and any option order", () => {
    const scratch = buildPromoterScratch();
    const space = runScratchScript(scratch, ["--tasks", scratch.tasksDir, "--since", "v0.1.0"]);
    assert.equal(space.status, 0, `a valid advisory run must stay non-blocking (exit 0); stderr: ${space.stderr}`);
    assert.equal(space.stderr, "", "a valid advisory run must print nothing on stderr");
    // The valid advisory FINDING stays advisory: it is reported, not enforced.
    assert.ok(space.stdout.includes("[READY] draft-fire"), `the READY finding must still be reported; got:\n${space.stdout}`);
    assert.ok(space.stdout.includes("1/3 candidate(s) are actionable READY"), `the summary must be unchanged; got:\n${space.stdout}`);

    for (const args of [
        [`--tasks=${scratch.tasksDir}`, "--since=v0.1.0"],
        ["--mode=promoter", "--since", "v0.1.0", "--tasks", scratch.tasksDir],
        ["--since=v0.1.0", "--mode=promoter", `--tasks=${scratch.tasksDir}`],
    ]) {
        const r = runScratchScript(scratch, args);
        assert.equal(r.status, 0, `${JSON.stringify(args)}: exit 0; stderr: ${r.stderr}`);
        assert.equal(r.stderr, "", `${JSON.stringify(args)}: nothing on stderr`);
        assert.equal(r.stdout, space.stdout, `${JSON.stringify(args)}: must produce the same report as the space form`);
    }
});

test("CLI: --help prints the usage and the invocation contract to stdout and exits 0", () => {
    const res = spawnSync("node", [SCRIPT, "--help"], { encoding: "utf8" });
    assert.equal(res.status, 0, `--help must exit 0; stderr: ${res.stderr}`);
    assert.equal(res.stderr, "", "--help must print nothing on stderr");
    assert.equal(res.stdout.split("\n")[0], USAGE_LINE);
    // The policy a user needs in order to predict the usage errors above.
    for (const phrase of [
        "at most once",
        "release-only",
        "unknown option",
        "Exit codes:",
        "64 = usage error",
    ]) {
        assert.ok(res.stdout.includes(phrase), `--help must document the invocation contract (missing: ${phrase}); got:\n${res.stdout}`);
    }
    // --help alongside otherwise-valid arguments still prints help and exits 0.
    const scratch = buildPromoterScratch();
    const withValid = runScratchScript(scratch, ["--tasks", scratch.tasksDir, "--help"]);
    assert.equal(withValid.status, 0, `--help with valid arguments must exit 0; stderr: ${withValid.stderr}`);
    assert.equal(withValid.stdout, res.stdout, "--help must print the same text whatever valid arguments accompany it");
});

// Build a scratch repo holding a committed, handshake-valid release manifest
// (commit M, parent P), then advance HEAD past M — the situation the wrapper's
// historical verification passes `--commit <M>` for. Mirrors the Go fixture
// (internal manifest tests: empty records with zero_records_confirmed).
function buildHistoricalManifestScratch() {
    const scratch = buildPromoterScratch();
    const { dir } = scratch;
    const git = (args) => {
        const r = spawnSync("git", ["-C", dir, ...args], { encoding: "utf8" });
        if (r.status !== 0) throw new Error(`git ${args.join(" ")} failed: ${r.stderr}`);
        return r.stdout.trim();
    };
    const evaluatedCommit = git(["rev-parse", "HEAD"]);
    const evaluatedTree = git(["rev-parse", "HEAD^{tree}"]);
    const manifest = {
        schema_version: 1,
        release_base: { kind: "root", value: null },
        evaluated_commit: evaluatedCommit,
        evaluated_tree: evaluatedTree,
        manifest_parent_commit: evaluatedCommit,
        reconciliation: {
            status: "confirmed",
            scope: "whole repository history through evaluated_commit",
            zero_records_confirmed: true,
        },
        records: [],
    };
    mkdirSync(join(dir, ".vh-agent-harness"), { recursive: true });
    writeFileSync(join(dir, ".vh-agent-harness", "release-defer-dispositions.json"), JSON.stringify(manifest, null, 2) + "\n");
    git(["add", ".vh-agent-harness/release-defer-dispositions.json"]);
    git(["commit", "-q", "-m", "release-defer manifest"]);
    const manifestCommit = git(["rev-parse", "HEAD"]);
    // HEAD moves past M: without --commit the HEAD-anchored handshake no longer
    // holds, which is exactly why the historical flow anchors at M.
    writeFileSync(join(dir, "later.txt"), "later\n");
    git(["add", "-A"]);
    git(["commit", "-q", "-m", "after the manifest"]);
    return { ...scratch, manifestCommit, evaluatedCommit };
}

test("CLI: a valid historical release --commit is accepted wherever it appears and anchors the evaluation", () => {
    const scratch = buildHistoricalManifestScratch();
    const forms = [
        ["--mode=release", "--release-version", "v0.2.0", "--commit", scratch.manifestCommit],
        ["--commit", scratch.manifestCommit, "--release-version=v0.2.0", "--mode=release"],
        ["--mode=release", `--commit=${scratch.manifestCommit}`],
    ];
    for (const args of forms) {
        const r = runScratchScript(scratch, args);
        assert.equal(r.status, 0, `${JSON.stringify(args)}: a valid historical verification must pass (exit 0); stderr: ${r.stderr}`);
        assert.equal(r.stderr, "", `${JSON.stringify(args)}: nothing on stderr`);
        const envelope = JSON.parse(r.stdout);
        assert.equal(envelope.classification, "clear", `${JSON.stringify(args)}: classification`);
        assert.equal(envelope.evaluated_ref, scratch.manifestCommit, `${JSON.stringify(args)}: the evaluation must anchor at the --commit`);
        assert.equal(envelope.evaluated_commit, scratch.evaluatedCommit, `${JSON.stringify(args)}: the manifest's evaluated commit is its parent`);
    }

    // Without --commit the anchor is HEAD (now past M): the handshake refuses
    // as an EVALUATOR error (exit 2, JSON envelope on stdout) — a result, not
    // a usage error.
    const head = runScratchScript(scratch, ["--mode=release"]);
    assert.equal(head.status, 2, `HEAD-anchored evaluation past M must be an evaluator error (exit 2); got:\n${head.stdout}${head.stderr}`);
    assert.equal(head.stderr, "", "an evaluator error is reported in the JSON envelope, not on stderr");
    assert.match(JSON.parse(head.stdout).error, /^handshake failed/);

    // A malformed --commit value stays the evaluator's own error (exit 2): the
    // invocation contract does not re-classify it as a usage error.
    const malformed = runScratchScript(scratch, ["--mode=release", "--commit", "abc"]);
    assert.equal(malformed.status, 2, `a malformed --commit must stay an evaluator error (exit 2); got ${malformed.status}`);
    assert.match(JSON.parse(malformed.stdout).error, /--commit must be a 40-char lowercase hex SHA/);

    // --commit outside release mode IS a usage error, even with a well-formed SHA.
    const outside = runScratchScript(scratch, ["--commit", scratch.manifestCommit]);
    assert.equal(outside.status, USAGE_EXIT);
    assert.equal(outside.stdout, "");
});

test("CLI: release mode still accepts and ignores --since and --tasks (documented, unchanged)", () => {
    const scratch = buildHistoricalManifestScratch();
    const plain = runScratchScript(scratch, ["--mode=release", "--commit", scratch.manifestCommit]);
    const withIgnored = runScratchScript(scratch, [
        "--mode=release",
        "--commit", scratch.manifestCommit,
        "--since", "v0.1.0",
        "--tasks", join(scratch.dir, "no-such-tasks-dir"),
    ]);
    assert.equal(withIgnored.status, 0, `--since/--tasks must not be rejected in release mode; stderr: ${withIgnored.stderr}`);
    assert.equal(withIgnored.stderr, "");
    assert.equal(withIgnored.stdout, plain.stdout, "release mode must evaluate identically with and without --since/--tasks");
});

// ---------------------------------------------------------------------------
// O5_TMP — git-subprocess helpers (gitCapture / gitSuccess / gitEnv /
// allocCaptureDir) and checker parity under the strict sandbox.
//
// The checker was rewritten from execFileSync(stdio:pipe) to a FILE-BACKED
// stdout capture (spawnSync with stdio:["ignore", fd, "ignore"]) so libuv no
// longer allocates the socketpair(AF_UNIX) that NetDeny blocks under the strict
// sandbox. The tests below pin:
//
//   1. PARITY: for every git op the checker uses, the file-backed capture
//      produces byte-identical stdout to a pipe baseline (the pre-rewrite
//      behavior). This proves the rewrite changed the TRANSPORT, not the bytes.
//   2. HELPER SAFETY: capture dirs are cleaned up on success / nonzero / large
//      output; allocCaptureDir returns exclusive unique dirs; gitSuccess
//      reports exit status faithfully.
//
// These run UNCONTAINED (plain node) — the parity baseline is itself a pipe
// capture, which only works outside the sandbox. The Phase-0 probe
// (tmp/o5-phase0) already PROVED the file-backed path works UNDER the strict
// sandbox end-to-end; the Go integration test
// (tests/integration/defer_triggers_test.go) observes the crux through the real
// wrapper.
// ---------------------------------------------------------------------------

// Copy the template script into a scratch dir and import THAT copy so the
// helpers' repoRoot() (path.resolve(__dirname,"..","..")) resolves to the
// scratch dir — capture-dir allocation lands in scratch/tmp, NOT the template
// source tree (templates/core/tmp would pollute the embed root).
const HELPER_SCRATCH = mkdtempSync(join(tmpdir(), "cdt-o5-"));
{
    const scriptCopy = join(HELPER_SCRATCH, ".opencode", "scripts", "check-defer-triggers.mjs");
    mkdirSync(join(HELPER_SCRATCH, ".opencode", "scripts"), { recursive: true });
    writeFileSync(scriptCopy, readFileSync(SCRIPT, "utf8"));
}
const O5 = await import(pathToFileURL(join(HELPER_SCRATCH, ".opencode", "scripts", "check-defer-triggers.mjs")).href);

// Build a hermetic scratch git repo with a prior tag and post-tag changes, so
// every git op the checker uses (describe / diff / rev-parse / show / tag) has
// real content to return. Returns the repo dir.
function scratchRepoForHelpers() {
    const dir = mkdtempSync(join(tmpdir(), "cdt-o5-repo-"));
    const git = (args) => spawnSync("git", ["-C", dir, ...args], { encoding: "utf8" });
    git(["init", "-q"]);
    git(["config", "user.email", "t@t"]);
    git(["config", "user.name", "t"]);
    git(["config", "commit.gpgsign", "false"]);
    writeFileSync(join(dir, "fileA.go"), "package main\n");
    writeFileSync(join(dir, "fileB.go"), "package main\n");
    git(["add", "-A"]);
    git(["commit", "-q", "-m", "initial"]);
    git(["tag", "v0.1.0"]);
    writeFileSync(join(dir, "fileA.go"), "package main\n// changed in arc\n");
    writeFileSync(join(dir, "fileC.go"), "package main\n");
    git(["add", "-A"]);
    git(["commit", "-q", "-m", "post-tag changes"]);
    return dir;
}

// Pipe baseline: the PRE-REWRITE capture shape (execFileSync used
// stdio:["ignore","pipe","ignore"]). Used to prove the file-backed capture
// produces identical bytes.
function pipeBaseline(args, cwd) {
    const r = spawnSync("git", args, { cwd, encoding: "utf8", stdio: ["ignore", "pipe", "ignore"], env: O5.gitEnv() });
    if (r.error) throw r.error;
    return r.stdout;
}

// PARITY: file-backed gitCapture must return byte-identical stdout to the pipe
// baseline for every git op the checker uses. Parameterized over the actual
// call sites (G01/G02/G04/G05/G08/G09 + the rev-parse --verify captures).
test("O5 gitCapture parity: file-backed capture == pipe baseline for every checker git op", () => {
    const repo = scratchRepoForHelpers();
    const cases = [
        ["describe", "--tags", "--abbrev=0"],              // G01/G10 resolveSince/gitLatestTag
        ["diff", "--name-only", "v0.1.0"],                 // G02 changedPathsSince
        ["show", "HEAD:fileA.go"],                         // G04 gitShowHeadBlob
        ["rev-parse", "HEAD:fileA.go"],                    // G05 gitHeadBlobSha
        ["rev-parse", "--verify", "--quiet", "HEAD^"],     // G06 gitHeadParent
        ["rev-parse", "--verify", "--quiet", "HEAD^^{tree}"], // G07 gitHeadParentTree
        ["diff", "--name-only", "HEAD^..HEAD"],            // G08 gitDiffHeadRange
        ["tag", "--merged", "HEAD", "--sort=-v:refname"],  // G09 gitLatestTag(excludeVersion)
        ["rev-parse", "--verify", "--quiet", "refs/tags/v0.1.0"], // G03 capture form (status uses gitSuccess)
    ];
    for (const args of cases) {
        const expected = pipeBaseline(args, repo);
        const got = O5.gitCapture(args, repo);
        assert.equal(got, expected, `gitCapture(${args.join(" ")}) must equal pipe baseline`);
    }
});

// gitCapture returns RAW UNTRIMMED stdout (callers do their own trim/split).
test("O5 gitCapture returns raw untrimmed stdout (trailing newline preserved)", () => {
    const repo = scratchRepoForHelpers();
    // git describe prints "v0.1.0\n" — the raw stdout includes the newline.
    const got = O5.gitCapture(["describe", "--tags", "--abbrev=0"], repo);
    assert.equal(got, "v0.1.0\n", "gitCapture must NOT trim stdout (callers trim)");
});

// Nonzero git exit throws GIT_NONZERO (mirrors the pre-rewrite execFileSync
// throw so existing try/catch callers are unchanged).
test("O5 gitCapture throws GIT_NONZERO on a nonzero git exit", () => {
    const repo = scratchRepoForHelpers();
    // rev-parse --verify of a missing ref exits 1.
    assert.throws(
        () => O5.gitCapture(["rev-parse", "--verify", "--quiet", "refs/tags/totally-bogus-xyz"], repo),
        (e) => e.code === "GIT_NONZERO" && typeof e.status === "number" && e.status !== 0,
        "gitCapture must throw with code GIT_NONZERO + a numeric status on nonzero git exit",
    );
});

// Cleanup on SUCCESS: the capture dir is removed after a successful gitCapture.
test("O5 gitCapture cleans up the capture dir on success", () => {
    const before = deferGitEntries();
    const repo = scratchRepoForHelpers();
    const out = O5.gitCapture(["describe", "--tags", "--abbrev=0"], repo);
    assert.equal(out, "v0.1.0\n");
    const after = deferGitEntries();
    assert.deepEqual(after, before, "no new defer-git-* capture dir must remain after a successful gitCapture");
});

// Cleanup on NONZERO: the capture dir is removed even when gitCapture throws.
test("O5 gitCapture cleans up the capture dir on a nonzero (throwing) call", () => {
    const before = deferGitEntries();
    const repo = scratchRepoForHelpers();
    assert.throws(() => O5.gitCapture(["rev-parse", "--verify", "--quiet", "refs/tags/bogus-cleanup"], repo));
    const after = deferGitEntries();
    assert.deepEqual(after, before, "no new defer-git-* capture dir must remain after a throwing gitCapture");
});

// LARGE output: file-backed capture reads the full stdout past the pipe buffer.
test("O5 gitCapture captures large output intact (past the 64KiB pipe buffer)", () => {
    const repo = scratchRepoForHelpers();
    // Write a file well past the 64KiB pipe buffer and commit it.
    const big = "x".repeat(200000) + "\n";
    writeFileSync(join(repo, "fileBig.go"), big);
    const git = (args) => spawnSync("git", ["-C", repo, ...args], { encoding: "utf8" });
    git(["add", "-A"]);
    git(["commit", "-q", "-m", "big file"]);
    const expected = pipeBaseline(["show", "HEAD:fileBig.go"], repo);
    assert.ok(Buffer.byteLength(expected, "utf8") > 65536, "fixture must exceed the pipe buffer");
    const got = O5.gitCapture(["show", "HEAD:fileBig.go"], repo);
    assert.equal(got, expected, "large file-backed capture must equal pipe baseline");
    assert.equal(got, big, "large capture must be byte-complete");
});

// CONCURRENCY / uniqueness: allocCaptureDir returns a unique exclusive dir every
// call, and each is removable. The exclusive mkdir (recursive:false) is the real
// collision/symlink defense — randomUUID is not the sole defense.
test("O5 allocCaptureDir returns unique exclusive dirs (collision/symlink defense)", () => {
    const dirs = new Set();
    const N = 30;
    for (let i = 0; i < N; i++) {
        const d = O5.allocCaptureDir();
        // Each call returns a distinct path.
        assert.ok(!dirs.has(d), `allocCaptureDir returned a duplicate dir: ${d}`);
        dirs.add(d);
        // The dir exists and was created exclusively (a second mkdirSync on it
        // must fail EEXIST — proving recursive:false semantics).
        assert.ok(existsSync(d), `capture dir not created: ${d}`);
        assert.throws(
            () => mkdirSync(d, { recursive: false }),
            (e) => e.code === "EEXIST",
            "re-creating an allocated capture dir must fail EEXIST (exclusive-create defense)",
        );
    }
    // Cleanup: every allocated dir is removable.
    for (const d of dirs) {
        rmSync(d, { recursive: true, force: true });
        assert.ok(!existsSync(d), `capture dir not removed: ${d}`);
    }
});

// gitSuccess: true iff git exits 0; false on nonzero or spawn error.
test("O5 gitSuccess reports exit status faithfully", () => {
    const repo = scratchRepoForHelpers();
    assert.equal(O5.gitSuccess(["rev-parse", "--verify", "HEAD"], repo), true, "HEAD verify must succeed");
    assert.equal(O5.gitSuccess(["rev-parse", "--verify", "--quiet", "refs/tags/v0.1.0"], repo), true, "existing tag must succeed");
    assert.equal(O5.gitSuccess(["rev-parse", "--verify", "--quiet", "refs/tags/totally-bogus-xyz"], repo), false, "missing tag must fail (status-only)");
    assert.equal(O5.gitSuccess(["rev-parse", "--verify", "--quiet", "refs/tags/another-bogus-9f3c2a1b"], repo), false, "missing tag must fail");
});

// Helper: list defer-git-* entries under the helper scratch tmp. Used by the
// cleanup tests to prove no capture dir leaks.
function deferGitEntries() {
    const tmpBase = join(HELPER_SCRATCH, "tmp");
    if (!existsSync(tmpBase)) return [];
    return readdirSync(tmpBase).filter((n) => n.startsWith("defer-git-")).sort();
}

// gitEnv overrides the $HOME-rooted git config paths that are FATAL under the
// strict sandbox (HOME is outside the read profile). This is a regression guard:
// a future refactor that drops the GIT_CONFIG_COUNT/KEY/VALUE overrides would
// re-introduce the "git diff <tag> → cannot use ~/.config/git/ignore as exclude
// file" fatal that degrades the checker to "git unavailable" under the sandbox.
test("O5 gitEnv overrides $HOME-rooted git config paths (excludesFile/attributesFile fatal guard)", () => {
    const env = O5.gitEnv();
    // GIT_CONFIG_GLOBAL=/dev/null neutralizes ~/.gitconfig.
    assert.equal(env.GIT_CONFIG_GLOBAL, "/dev/null");
    // core.excludesFile override: `git diff <ref>` applies excludes when
    // comparing a ref to the WORKING TREE; an unreadable
    // ~/.config/git/ignore is FATAL ("cannot use ... as an exclude file").
    // core.attributesFile: same class (~/.config/git/attributes).
    // The COUNT/KEY/VALUE mechanism is git's in-process config override.
    assert.equal(env.GIT_CONFIG_COUNT, "2");
    assert.equal(env.GIT_CONFIG_KEY_0, "core.excludesFile");
    assert.equal(env.GIT_CONFIG_VALUE_0, "/dev/null");
    assert.equal(env.GIT_CONFIG_KEY_1, "core.attributesFile");
    assert.equal(env.GIT_CONFIG_VALUE_1, "/dev/null");
    // Must not mutate process.env (scoped to the git subprocess only).
    assert.notEqual(env, process.env);
    assert.equal(process.env.GIT_CONFIG_COUNT, undefined, "gitEnv must not leak GIT_CONFIG_COUNT into process.env");
});
