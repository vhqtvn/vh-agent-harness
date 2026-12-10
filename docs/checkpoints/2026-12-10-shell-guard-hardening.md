# Checkpoint: Shell-guard Hardening — Two Commits Landed, Three Slices Parked, the Rest Deferred — 2026-12-08 to 2026-12-10

- **Date:** 2026-12-08 to 2026-12-10 (UTC). The lane began after the operator's OpenCode restart of 2026-12-07.
- **Status:** PARKED. Two commits are on `main` (S1 and step 1), none pushed by this lane. Three slices are parked with their work preserved locally (the S2 plugin half, step 2a, step 2b). Plan steps 3–9 are deferred and were not started. This is a parked lane, not a completed programme.
- **Carried openly:** the holes that are open at `HEAD` (§5); one inaccurate sentence in the step-1 commit message (§2.3); the operator's "cả 3" choice is on record without its referent (§13); one card in the pool was moved to `working` by another session during the closeout (§16.3); the binary on `PATH` predates step 1, so a session that resolves that binary does not have the deny yet (§7).
- **Scope of record:** what landed, what is parked, why review did not converge, and what is still open. This is a record, not a plan: nothing here transitions a lifecycle or closes an operator decision.
- **Authorship:** build agent, over several sessions. The closeout session re-derived the state of `HEAD`, the hole classifications of §5, and the three legs of §6, and wrote this file.
- **Evidence tiers:**
  - `[re-derived]` — the command ran in the closeout session on the tree named next to it; its receipt is under `.local/coordinator/reports/shell-guard-hardening/CLOSEOUT/` (local, gitignored; the lane's ledger is `LEDGER.md` in the parent directory).
  - `[receipt]` — read from a receipt of an earlier session of this lane; the underlying command was not run again for this file.
  - `[reported]` — a review round or the plan brief asserted it; the command was not run again for this file.
  - `[coordinator-reported]` — stated by the coordinator; not verified here.

## TL;DR

Two commits landed. `83797e2` (S1) synchronises the documentation of the exec contract, the rule shape and the enforcement claims with the code; it changes no decision code. `82387d8` (step 1) makes the Go binary deny rg's program-executing flags, `--pre` and `--hostname-bin`, at the `exec-ro` classifier and at the `exec` gate, and tightens two more exec-ro rules (§2). Neither commit touches the shell-guard plugin's rules. The deny set for real git mutations is unchanged after both, and that is shown by tests: 168 of 168 must-deny cases by case identity, and a live bridge with no skipped row (§6).

Three slices did not land. The S2 plugin half (an rg flag rule in the plugin) stopped after seven blocked review rounds; step 2a (sort's output flag in every form) stopped after one; step 2b (a malformed rule must fail closed) stopped after six. In each, reviewers found a shape that the slice's contract did not cover, and several of those shapes already exist at `HEAD` (§4, §5). Their work is preserved in local snapshots that are not in git and may be lost (§3).

What the lane did not produce is the piece the reviews kept asking for: an accepted statement of what the plugin does and does not guarantee. Until the operator chooses between the two candidate contracts, further plugin-level rules are likely to meet the same reviews (§4.3, §14).

Six draft cards now carry the open items (§16). None of them has a mechanical trigger; each names the condition under which it should be taken up, and four of them wait on an operator decision.

## 1. The batch

### 1.1 Commits

Order is the order on `main`. The operator pushed up to `12783ba`; the ten commits after it, which include the v0.32.0 follow-up batch, were unpushed when this file was written.

| Slice | Commit | Subject | Files | +/− |
|---|---|---|---|---|
| S1 | `83797e2cd5b8e2b9b036527356f7a255f891e364` | `docs(shell-guard): sync the exec contract, the rule shape and the enforcement claims with the code` | 31 | 350/136 |
| Step 1 | `82387d8c0c3ef8d6043f7645d46ecda3d479c09b` | `fix(exec): deny rg's program-executing flags at the exec-ro and exec gates` | 11 | 2163/47 |

`[re-derived]` `git log --oneline -n 3` and `git show --stat` at `82387d8`; `git merge-base --is-ancestor <sha> main` exits 0 for both. The parent of S1 is `85e75fb`. Neither slice was work on an existing card, and neither commit carries a `Task-Card:` trailer `[re-derived]` (`git show -s --format=%B` for both).

### 1.2 What each commit does, and how it was verified

"Full set" is `gofmt -l .` (empty), `go vet ./...`, `go build ./...`, `go test ./... -count=1`, `make test-js`. "Gate" is the committer's own four-seat review before the commit.

| Slice | Change | Verification bound to `HEAD` + slice | Standalone reviews |
|---|---|---|---|
| S1 | Documentation of the exec contract, the rule shape and the enforcement claims brought in line with the code: 31 files. The rule modules (`shell-guard-core.js`, `forbidden-patterns.core.js`, `forbidden-patterns.js`, `forbidden-patterns.project.js`, `internal/permconfig/tables.go`, `internal/schema/forbidden_patterns.go`) changed in comments only. Three runtime message strings were reworded, text only: the remedy (3) deny notice in `shell-guard.js`, and the escape-hatch and shell-guard lines in `compaction-primitives.js` | `[receipt]` PASS 12/12 on `85e75fb` + slice (`S1/FULL-summary.txt`): live bridge 238 subtests PASS, 0 FAIL, 0 SKIP; must-deny 168/168 on template and rendered; JS guard 11/11; mutation probe 0; doctor HEALTHY, 0 problem(s), 1 warning(s); eslink digest re-derived through the probe five times, ledger delta empty | Five rounds, all approve; gate approve 4/4 |
| Step 1 | The Go layers of the stopped S2 slice, landed alone (§2) | `[receipt]` PASS 14/14 on `83797e2` + slice (`S2X/FULL-summary.txt`, binding `77af39fe…`): full set; live bridge 238 subtests PASS, 0 FAIL, 0 SKIP; must-deny 168/168 on template and rendered; classify-only verdict-delta table over 2,447,490 argv vectors, 0 unexpected | R1 blocked (fixed), R2–R4 approve 4/4; gate approve 4/4; every seat returned on its first attempt |

### 1.3 Bound digests

sha256 of `git diff <parent> <commit>`, recomputed from git in the closeout session `[re-derived]`. A later reader can recompute them with that one command.

| Slice | sha256 of the committed diff |
|---|---|
| S1 | `2fb489a947c518017f25108b104c0dd9caa075a9a6b53669a668bd0c0399bf5f` |
| Step 1 | `520990d1d01fc52c15fcacb6be7a8f315338d2568e23865c4031ce6d9e75e2f9` |

Step 1's pre-commit binding was `77af39fe9744578258685846622c05230a0eb25f9cfc420cb9de6e92e4db4997`, the tracked diff only; the working tree then also held two untracked files, which is why it differs from the committed-diff digest. The committed blobs were re-digested after the commit and equal the per-file digests of the binding receipt `[receipt]`.

## 2. What landed

### 2.1 S1 — `83797e2`

A documentation sync. It makes `README.agent.md`, `docs/ai/shell-execution.md` and their templates say what the engine does. It makes no rule stricter or looser: the rule modules changed in comments only, and the three reworded strings are message text. It resolved twelve items of the shell-guard study and left six to later slices (items 2, 3, 7, 8, 12, 13), which belong to the parked and deferred slices (§3, §4.3).

### 2.2 Step 1 — `82387d8`

Quoted from `docs/ai/shell-execution.md` and `README.agent.md` at `82387d8`, as they read now.

**Stricter: rg's program-executing flags are denied at two gates.**

> `vh-agent-harness exec-ro rg …` denies either flag in its attached and in its separated form (`--pre=./x.sh`, `--pre ./x.sh`), wherever it stands. A `--` that ripgrep consumes as the VALUE of the option before it (`rg -e -- --pre=./x.sh .`) is no options terminator, so a flag after it is still denied. After a real `--` the spelling is an operand: `rg -- --pre=x f` searches for the literal and is allowed.

> `vh-agent-harness exec rg …` denies a direct `rg` payload carrying either flag, in the same forms. That gate does not default-deny: `find -delete`, `sort -o`, `sed -i` and git write flags through `exec` are what `exec` exists to run.

> Every denial names the flag, what it runs, and the remedy — "To search for a flag literal that carries no whitespace, write the pattern after `--`." A flag-shaped literal that carries whitespace stays subject to the option-text rule below, even after a `--`.

**Stricter: two exec-ro rules were tightened.** Every `-o…` argument to sort is denied (`sort -oout in` and the one argument `sort -o out in`). An argument that begins with a dash and carries whitespace is denied as option text, unless it is a `--name=value` whose name carries no whitespace and is not a prefix of a denied flag or of a git global flag.

**Named exception — the quoted-operand loosening (reviewed).**

> `exec-ro` classifies the real arguments, so under `exec-ro` a flag-shaped fragment INSIDE ONE quoted operand is treated as data — the receiving program cannot read it as an option:

| Command | Verdict | Why |
|---|---|---|
| `vh-agent-harness exec-ro git log --grep "a --output=b"` | ALLOWED | `a --output=b` is one argument: the pattern |
| `vh-agent-harness exec-ro git diff --output=tmp/out.txt` | STILL DENIED | the flag is its own argument |
| `vh-agent-harness exec-ro git log --grep=x --output=f` | DENIED | the flag is its own argument |

The same three rows are in `README.agent.md`:

> One consequence is a reviewed loosening: under exec-ro a flag-shaped fragment INSIDE ONE quoted operand is data, because the receiving program cannot read it as an option — `exec-ro git log --grep "a --output=b"` is ALLOWED, while `exec-ro git diff --output=tmp/out.txt` is STILL DENIED and `exec-ro git log --grep=x --output=f` is DENIED (the flag is its own argument).

The loosening rests on one premise, stated in the same document: the runtime backend hands the program the SAME arguments the classifier read.

**Known limit — a bare `rg --pre=…` is not denied.**

> **KNOWN LIMIT — a bare `rg --pre=…` is not denied.** The plugin returns `allow` for a bare `rg --pre=./x.sh pat .`, and the permission table lists `rg *` as allow, so nothing prompts for it. The remedy is `vh-agent-harness exec-ro rg …` (or `vh-agent-harness exec rg …`), which denies the flag. A raw-string rule in the plugin cannot close this: a command substitution can assemble the flag at run time, so such a rule never converges.

**Known limit — the `exec` gate reads a direct `rg` payload only.**

> The `exec` gate reads a DIRECT `rg` payload only — the payload's first word must be `rg`. A launcher or a path-spelled binary in front of it (`vh-agent-harness exec env rg --pre=x .`, `vh-agent-harness exec ./rg --pre=x .`) and a shell payload (`vh-agent-harness exec bash -c 'rg --pre=x .'`) are not scanned. `exec-ro` denies the first two by default (the leading binary is not in the read-only set); for a shell payload, call `exec-ro rg …` directly.

**Named exception — a value position is not skipped.**

> A value position is not skipped, deliberately. `rg -e --pre=x pat` is denied although ripgrep would read `--pre=x` as the pattern. Skipping a value position would make the deny depend on ripgrep's option table, and an option the table does not know is read as value-taking. Write the pattern after `--` instead.

**Known limit — neither gate closes the environment.**

> Not closed by either gate. A configuration file named by the inherited `RIPGREP_CONFIG_PATH` environment variable can carry `--pre`, and `-z` / `--search-zip` runs decompression binaries found on `PATH`.

**Residuals in the exec-ro classifier, as the README states them:** a sort short cluster with another letter ahead of the `o` (`sort -ro out in`) and an abbreviation of `--output` (`sort --o=out in`) "are not read as `-o` — known residuals". Step 2a, which was meant to close them, is parked (§3).

### 2.3 Erratum in the step-1 commit message

Not amended: the commit is on `main`, and a reword would be a history rewrite. An operator may reword before pushing.

- **`82387d8` (step 1).** The message says sort's `-o` "is matched as a prefix of the argument (`-oout`, and the one argument `"-o out"`), which the string form denied only through its re-split." The clause is true only for the one argument `"-o out"`. `-oout` was allowed by the earlier rule, which matched `-o` exactly, and is newly denied. The landed document states it correctly.

## 3. What is parked and where

All three locations are inside `.local/coordinator/reports/shell-guard-hardening/`, which is gitignored. They exist only on this machine and may be lost. None of this work is in the tree.

| Parked slice | What it is | Where | Digest of the preserved diff |
|---|---|---|---|
| S2 plugin half | An rg flag rule in the plugin (`--pre`, `--hostname-bin`, attached, separated and assembled by quotes), with its flag-rule engine, a flag-rule section for the doc, and two plugin-level test hunks | `S2/SNAPSHOT/`: `s2-tracked.patch`, `files/` (15 files on `83797e2`), `scratch/` (`flag-section.js`, `docs-flag-section.md`), `parked/` (9 files, index `PARKED.md`) | `b3b0d32c8472321eb19fa62875e7853b1d3f63a12ea7cd508d929df673b980e5` (sha256 of `s2-tracked.patch`) |
| Step 2a | A reader for GNU sort's options that denies `-o` and `--output` in every form | `S2X-2A/SNAPSHOT/`: `s2a-tracked.patch`, `files/` (8 files); stop record `S2X-2A/S2A-STOP.md`; review record `S2X-2A/R1-review-result.md` | `b73daa2585e2f99d92d2be6200274a63e35d5f6c98a2dbc085ab25e4c6a5c754` |
| Step 2b | A rule-schema check in the plugin: the rule set is inspected once and a malformed rule gives a controlled deny with a named message; the loader reports every load fault; a stricter doctor validator; its bridge tests | `S2X-2B/SNAPSHOT/`: `s2b-tracked.patch`, `files/` (19 files); stop record `S2X-2B/S2B-STOP.md`; review records `S2X-2B/R1…R6-review-result.md` | `470d4c16fe001f508cc778654e8b289f19da13a35204f6ff64844cef3df448af` |

`[receipt]` Each parked tree passed the full verification before it was set aside: S2 PASS 61/61 (live bridge 474 subtests, 0 FAIL, 0 SKIP); step 2a PASS 14/14; step 2b PASS 14/14. Each snapshot was checked file by file against its manifest when the next step began (12 + 3 + 9 files for S2, 8 for step 2a, 19 for step 2b; no mismatch). Receipts of every verification run are beside the snapshots (`S2/`, `S2X/`, `S2X-2A/`, `S2X-2B/`), with earlier rounds archived under `S2X/R1`…`R3`, `S2X-2A/R0` and `S2X-2B/R0`…`R5`.

How to resume any of them: put the files back onto the base named in the snapshot's head file, or apply the patch, check the digests against the manifest, then re-verify and re-review. The step 2a and step 2b stop records carry the fix that was designed but deliberately not applied.

## 4. Why review did not converge

### 4.1 The shape of the failure

Each slice below was reviewed against a contract that said what it would deny. In every round the reviewers found a shape outside that contract, and the author confirmed the shape on the engine. The author fixed the shapes of rounds 1–6 of S2 and of rounds 1–5 of step 2b; the next round then found another.

| Slice | Rounds | Outcome | Blocking shape of the last round |
|---|---|---|---|
| S2 plugin half | 7, all `blocked` (BLOCK findings 9, 8, 2, 4, 5, 3, 4) | Stopped | Four new spellings that assemble `--pre` at run time inside a nested command (§5, rows 2–5) |
| Step 2a | 1, `blocked` | Stopped by the step's own rule (stop on uncertain semantics) | `sort -y -T -- -ro out in` admitted, GNU sort writes `out` (§5, row 6) |
| Step 2b | 6: `blocked`, `approve`, `approve`, `blocked`, `blocked`, `blocked` | Stopped by the step's own rule (stop if a malformed rule could open admission) | Two admission paths (§5, rows 18–19) |

No seat was silent in any review round of the lane's slices, and no retry or wait was needed. The premium tier is disabled in this repository's review roster. The review of this file itself is not recorded here.

### 4.2 The last rounds in plain terms

**S2, round 7.** The plugin reads the command as a string. The shell can build the flag at run time in more ways than a string rule can enumerate. Rounds 5–7 each closed the known spellings and the next found four more, all in the family "read what a nested command prints".

**Step 2a, round 1.** GNU sort keeps an obsolete option, `-y`. A separated non-numeric word after it is read as an option again. The proposed reader treated an unknown letter as consuming the next argument and then read the following `--` as the terminator; GNU sort reads `-T` as consuming the `--`, so `-ro out` is still an option and the file is written. The author confirmed the mechanism with harmless decoys (stdin only, no output flag) `[receipt]`.

**Step 2b, rounds 1–6.** In order: an overlay whose own import cannot be resolved was treated as absent; `existsSync` reports "absent" for any stat failure; a rule regex that overrides `exec` decides the match itself; a getter that overrides `exec` only after inspection does the same; the error formatter inside the new deny path could itself throw; and in round 6 the overlay's array is spread outside the loader's guard (an array with its own empty iterator drops every project rule) while a rule getter can replace `RegExp.prototype.test` during inspection.

### 4.3 The missing piece

Every one of those shapes asks the same question: which behaviour is the plugin responsible for? Reviewers blocked on shapes outside the slice's contract because the contract itself was never accepted. Several of the shapes already exist at `HEAD` (§5, rows 16, 18, 19), so a slice that fixes only its own shapes cannot make the plugin "safe" in general; it can only move the line.

The plan brief sets out the choice (§14.1). Under A, the plugin guarantees only the literal spelling of a command; computed arguments are a documented residual and the robust checks live in the Go layers. Under C+, risky tools are routed through `exec-ro` behind a narrow static outer grammar that refuses computed arguments before the wrapper starts. Until the operator chooses, further plugin-level rules are expected to meet the same reviews.

## 5. Holes still open

"Admitted by" names the layer that lets the command through. No hole command was executed; each row marked `re-derived` was classified on `82387d8` in the closeout session — the plugin rows through the rendered engine's classify-only bridge (`.opencode/plugins/shell-guard/eval.js`, plugin file sha256 `0d2b233ec8715e93bf5f349fa78df1ef9a72379b7e91bcc2c10c4fcffd67be6c`), the Go rows through the exec-ro classifier, the overlay rows on a staged copy of the `HEAD` templates. Receipt: `CLOSEOUT/01-holes-classify-only.txt`.

| # | Command string | Admitted by | Status | Note |
|---|---|---|---|---|
| 1 | `rg --pre=./x.sh pat .` (also `--pre ./x.sh pat .`, `rg --hostname-bin=./x.sh pat .`) | Plugin (`allow`) and the permission table (`rg *`) | `re-derived` | The known limit of §2.2; remedy `exec-ro rg …` |
| 2 | `rg "$(printf '%s' {-,-} p r e =./x.sh)" pat .` | Plugin | `reported` | S2 review round 7; confirmed on the engine then (`S2/X0-proposed-r7.txt`) |
| 3 | `vh-agent-harness exec-sandbox rg $(echo --pre)=$Y./x.sh pat .` | Plugin (parser path); the exec-sandbox kernel path has no Go backstop | `reported` | S2 review round 7 |
| 4 | `rg $(cat <<<$'--\x70re=x') pat .` | Plugin (degraded path, no parser) | `reported` | S2 review round 7 |
| 5 | `rg "$(printf -- '--p%s' 're=x')" pat .` | Plugin | `reported` | S2 review round 7 |
| 6 | `exec-ro sort -y -T -- -ro out in` | Go exec-ro classifier | `re-derived` (admitted) | GNU sort 9.4 writes `out` `[receipt]`; parked step 2a |
| 7 | `exec-ro uniq IN OUT` (also `uniq -- IN OUT`) | Go exec-ro classifier (`uniq *` is read-only; no rule models the second operand) | `re-derived` | The second operand is the output file |
| 8 | `date -s tomorrow` (also `date --set=tomorrow`) | Go exec-ro classifier | `re-derived` | Needs privilege to have an effect |
| 9 | `sed -n --sandbox -ni p f` | Go exec-ro classifier (a short cluster containing `i` is not matched) | `re-derived` | In-place write |
| 10 | `sed -n --sandbox --in-plac=.bak p f` | Go exec-ro classifier (abbreviation of `--in-place`) | `re-derived` | In-place write |
| 11 | `sort --compress-program=PROG in` | Go exec-ro classifier | `re-derived` | Runs PROG |
| 12 | `sort -T DIR in` | Go exec-ro classifier | `re-derived` | Writes temporary files under DIR |
| 13 | `git grep --open=x pat` | Go exec-ro classifier | `re-derived` (admitted) | git grep accepts unambiguous abbreviations of its long options `[receipt]` |
| 14 | `find . -exec rg --pre=x {} +` | Plugin | `re-derived` | exec-ro denies `find -exec` by the classifier's find rule `[receipt]` |
| 15 | `sed -n 'e rg --pre=x' f` | Plugin | `re-derived` | The script runs rg |
| 16 | `vh-agent-harness exec bash -c 'usermod -aG docker ops; bash -c "ls usermod"'` | Plugin's generic inspector carve-out, which has no end anchor; the binary's own gate uses the same engine | `re-derived` | Found in S1 (`S1/40`, `S1/50`, `S1/59`); the git forms are anchored |
| 17 | `vh-agent-harness exec rg --pre=./x.sh pat .` | Plugin allows; the Go `exec` gate denies | `re-derived` | The Go deny is pinned by unit tests |
| 18 | An overlay that exports an array with its own empty `Symbol.iterator` | Plugin loader (the array is spread outside its guard) | `re-derived` | Every project rule is silently dropped; found in step 2b round 6 |
| 19 | A rule whose `re` getter replaces `RegExp.prototype.test` while the engine inspects the rules | Plugin engine | `re-derived` | Every deny is disabled; found in step 2b round 6 |

Two more limits are documented rather than probed here: a configuration file named by `RIPGREP_CONFIG_PATH` can carry `--pre`, and `rg -z` runs decompression binaries from `PATH` (§2.2).

One correction to the lane's own records: the step 2b review described row 19 with a getter on `why`. At `HEAD` that variant is denied; a getter on `re` reproduces the admission `re-derived`.

## 6. Safety evidence for what landed

All runs are the author's. The reviewer seats and the committer could not re-run tests or compute hashes; they checked byte sizes and read the receipts. "Must-deny" is the 168-case group of the rule-level case file (sha256 `78c2198504c78c54c7cabb5e9acb06246a613949c83b1ce7faa1fe6154990d8b`), checked by case identity against the template and the rendered rule file.

| Tree | Must-deny by identity | Live bridge (`VH_REQUIRE_LIVE_BRIDGE=1`) | Other | Tier |
|---|---|---|---|---|
| `85e75fb` + S1 | 168/168, template and rendered | 238 PASS, 0 FAIL, 0 SKIP | JS guard 11/11; mutation probe 0; full set PASS 12/12 | `[receipt]` `S1/FULL-summary.txt` |
| `83797e2` + step 1 (before the commit; binding `77af39fe…`) | 168/168, template and rendered | 238 PASS, 0 FAIL, 0 SKIP | Verdict-delta table: 2,447,490 argv vectors, 0 unexpected; deny→allow only inside the declared data shapes (12,260 vectors); 237 of 237 must-deny argv vectors denied by the new exec-ro. Full set PASS 14/14 | `[receipt]` `S2X/FULL-summary.txt`, `S2X/V-go-delta.txt` |
| `82387d8`, clean (2026-12-09) | 168/168, template and rendered | 238 PASS, 0 FAIL, 0 SKIP | 13 legs PASS 13/13; doctor HEALTHY, 0 problem(s), 1 warning(s) | `[receipt]` `S2X-FINAL/FULL-summary.txt` |
| `82387d8`, clean tree and clean export (2026-12-10, closeout) | 168/168, template and rendered (rule file sha256 `ae32b75c3529b4f8947d48fde6cc072cfd8707ebbdf4ffa4f36b6fa73708991f`) | 238 PASS, 0 FAIL, 0 SKIP | targeted, three legs; see below | `[re-derived]` `CLOSEOUT/02-must-deny-identity.txt`, `CLOSEOUT/03-targeted-go-tests.txt` |

What the 2026-12-10 run is, and is not:

- **Targeted, not a full set.** Three legs were run: the must-deny probe on both rule files, the live bridge in required mode, and the Go tests of `internal/execro` and `internal/cli`. The full set for `82387d8` is the 2026-12-09 row.
- **Run on a clean export.** Another session had begun to edit files in the working tree (a growing set: files under `internal/cli/`, and later `README.agent.md`), so the live bridge and the Go tests were run inside a `git archive HEAD` export of `82387d8`, which cannot contain those edits. The must-deny probe and a first `go test ./internal/execro ./internal/cli -count=1` had already run in the working tree between about 12:10Z and 12:14Z, while `git status` was still empty; that run printed `ok` for both packages (observed in the session's terminal; not a file receipt).
- **One leg failed in the export, for a reason that belongs to the export.** `go test ./internal/cli` inside the export reports two failing tests, `TestReleaseTag_Historical_RealHistory_H7f94070_DerivesM1` and `TestReleaseTag_Historical_RealHistory_AtM2_SupersededM1_Refuses`. Both stop at `git clone --shared` of the module's own directory, and a `git archive` export is not a git repository. No other test is reported. The same package passes on the real repository at `82387d8` in the full-set receipt of 2026-12-09. Diagnosis receipt: `CLOSEOUT/03a-export-cli-diagnosis.txt`. The two tests were not made to pass by any change; nothing was changed.

The verdict-delta counts are an author's run on the pre-commit tree, not a proof of safety for arbitrary commands. Clean transition state (the working tree equals the reviewed state) holds for this file only: at close the tree also carries files that another session is editing (under `internal/cli/`, and later `README.agent.md`), which this commit neither touches nor reviews.

## 7. Live-session status

`[coordinator-reported]` After the operator's OpenCode restart on 2026-12-07 the R8 engine was observed active: `vh-agent-harness exec-ro grep -n "git push" …` ran.

The step 1 deny takes effect only once the `vh-agent-harness` binary on `PATH` is rebuilt from this tree. That binary was not rebuilt. `[re-derived]` At 12:53Z on 2026-12-10 it was last written on 2026-11-23T20:29:37Z, sixteen days before step 1 was committed (2026-12-09T13:56:50Z). It reports `0.31.0 (1ba304a)`; `1ba304a` is the commit tagged `v0.31.0` (2026-11-23T19:49:09+07:00), an ancestor of step 1 seventy commits back `[re-derived]`. That label is set when the binary is linked and is not an authenticated provenance; the binary carries no VCS stamp. Which binary a live session invokes was not traced. No agent command carrying `rg --pre` was observed in a live session.

## 8. Incidents, disclosed

- A stray 6-byte file named `--` was written at the repository root by one of the author's probe lines (`sort -no -- -r`); it broke the author's own rule never to execute a writing sort. It was removed at once and no other file was written.
- Four small files and some empty directories were written one directory outside the repository by the first version of a snapshot script, which resolved its root one level too high. They were removed at once; the pre-existing siblings were untouched; the script now refuses to run unless its root is the repository top level.
- During the closeout two inline shell patterns broke on nested quotes. The stray fragments ran `sort -- -ro` (twice; it tried to read a file named `-ro`, nothing written), `git log --grep` (fatal: value required) and `rg -e --pre=x pat`, in which `--pre=x` was the value of `-e` and rg searched for that literal in a missing path. No program was executed and nothing was written.
- Reviewer seats left scratch files under `tmp/` in three rounds. In one round they broke `go build ./...` for the verification run; they were moved aside, the run was repeated and passed, and the others were removed.

## 9. Behavioral closure declarations

Declarations, not proofs.

```behavioral-closure
verdict: proven
path: the exec-ro classifier denying rg --pre and --hostname-bin on the real argv, and the exec gate denying a direct rg payload with either flag
verifier: go test ./... -count=1 on the committed tree, and TestShellGuardHook_LiveBridge in required mode
command: go test ./... -count=1; VH_REQUIRE_LIVE_BRIDGE=1 go test ./internal/permission -run TestShellGuardHook_LiveBridge -count=1 -v
result: proven
```

The unit tests assert the deny verdict, the notice text, and that the backend is not reached; the live bridge ran 238 subtests with none skipped. Tree: `82387d8` (committed tree `df3a06500f881ef105589266159124155b90c286`). Receipts: the full set on the clean tree, `S2X-FINAL/F-05-go-test.txt` and `S2X-FINAL/F-06-go-livebridge-required.txt` (2026-12-09) `[receipt]`; the same two commands before the commit, `S2X/F-05` and `S2X/F-06` `[receipt]`; the live bridge again on a clean export of the commit, `CLOSEOUT/03-targeted-go-tests.txt` (2026-12-10) `[re-derived]`. This is the path the tests executed; it says nothing about a live session, which is the next declaration.

```behavioral-closure
verdict: inconclusive
path: an agent's rg command carrying --pre or --hostname-bin being blocked inside a live OpenCode session that runs the rebuilt binary
verifier: none in a live session; the unit tests and the live bridge exercise the Go decision on the committed tree only
command: vh-agent-harness exec-ro rg --pre=./x.sh pat .
result: not-demonstrable
```

No such command was observed in a live session, and the binary on `PATH` is older than step 1 (§7).

## 10. Verification

| Claim | Verifying command or output | Verified |
|---|---|---|
| `HEAD` is `82387d8` and ten commits are unpushed | `git log --oneline -n 3`; `git status --short --branch` prints `## main...origin/main [ahead 10]` | yes |
| This file is the closeout's only change to the tree | `git status --short`: at the start of the closeout session (11:41Z) the tree was empty; from about 12:20Z it also lists files modified by another session and untouched here (a growing set: files under `internal/cli/`, and from about 13:00Z `README.agent.md`); the session wrote nothing else | yes, with that foreign dirt present |
| Both commits are on `main` | `git merge-base --is-ancestor 83797e2 main` and the same for `82387d8`, exit 0 | yes |
| Subjects, file counts and line counts of §1.1 | `git show --stat` for both commits | yes |
| Committed-diff digests of §1.3 | `git diff 85e75fb 83797e2 \| sha256sum`, `git diff 83797e2 82387d8 \| sha256sum` | yes |
| Doc and README sentences of §2.2 | `docs/ai/shell-execution.md` lines 127–195 and `README.agent.md` lines 2091–2206 at `82387d8` | yes |
| Full Go test set and live bridge on the final tree | `S2X-FINAL/F-05-go-test.txt` (33 packages ok, 0 FAIL) and `S2X-FINAL/F-06-go-livebridge-required.txt` (PASS, 238 subtests), 2026-12-09, clean tree `82387d8`; live bridge again on a clean export, 2026-12-10 (`CLOSEOUT/03-targeted-go-tests.txt`) | yes; the `internal/cli` package in the 2026-12-10 export only up to two `git clone --shared` tests that need a git repository (§6) |
| Must-deny cases by identity on the final tree | `node tmp/batch/r8-tooling/r8-probe.mjs <rule file> tmp/batch/r8-cases.json` on the template and the rendered rule file (the probe and the case file are local scratch copies of the release-followups tooling under `.local/coordinator/reports/release-followups/R8/tooling/` and may be lost): `cases=168 denied=168 allowed=0`, violations 0 | yes |
| Rows 1 and 6–19 of §5 (the admissions) | classify-only runs in the closeout session, receipt `CLOSEOUT/01-holes-classify-only.txt` | yes, for the plugin layer, the Go exec-ro classifier and the staged overlay shapes |
| Rows 2–5 of §5 | S2 review round 7, confirmed on the engine then | no, not re-run; `reported` |
| Row 6 of §5 (GNU sort writes the file) | harmless decoys in the step 2a session (`S2X-2A/S2A-STOP.md`) | no, not re-run; only the admit was re-derived |
| Row 16 of §5 is also admitted by the binary's own gate | receipts of the S1 session under `S1/` whose names begin `40`, `50` or `59` | no, not re-run |
| Snapshots match their manifests | file-by-file digest checks when each next step began | no, not re-run in the closeout; `[receipt]` |
| Verdict-delta counts of §6 | `S2X/V-go-delta.txt` | no, not re-run; `[receipt]` |
| Commit gate free at close | `.opencode/scripts/commit-gate.sh status` prints `{"status":"free"}` | yes, before this file's own review |
| The binary on `PATH` predates step 1 | `ls -l` of the resolved `vh-agent-harness` (modified 2026-11-23T20:29:37Z); `vh-agent-harness version` prints `0.31.0 (1ba304a)`, and `git log -1 1ba304a` shows the commit tagged `v0.31.0`; `git merge-base --is-ancestor 1ba304a 82387d8` exits 0; `git log -1 --format=%cI 82387d8` prints 2026-12-09T20:56:50+07:00 | yes, for the modification time and the reported label; which binary a live session invokes was not traced |
| Live-session behaviour of §7 and §9 | — | no |

## 11. Findings

- **A string-level rule in the plugin cannot enumerate the ways the shell can assemble a flag.** type: inference; source: seven S2 rounds (BLOCK findings 9, 8, 2, 4, 5, 3, 4), each closing the known spellings before the next found more; confidence: high for rg's `--pre`, medium as a general statement.
- **Review of a plugin slice does not converge without an accepted contract.** type: inference; source: the six step 2b rounds, four of which blocked on a shape outside the slice's contract and two of which approved; two of the blocking shapes were re-derived at `HEAD` (§5, rows 18 and 19); confidence: high.
- **Two rule-admission paths exist at `HEAD`, independently of the parked work.** type: fact; source: `CLOSEOUT/01-holes-classify-only.txt`; confidence: high (classification on staged copies of the `HEAD` templates, degraded mode only).
- **The exec-ro classifier admits eleven write or execution forms that its read-only table does not model.** type: fact; source: rows 6–13 of §5, eleven classified spellings (row 6 has two); confidence: high for the classified strings.
- **A deny rule for a tool's flags must model that tool's parser, not the spelling.** type: inference; source: step 2a round 1 (GNU sort's obsolete `-y`), step 1 review rounds (ripgrep's option arity, git's option abbreviations); confidence: high.
- **Go-layer checks are convergent where plugin-level rules were not.** type: fact; source: step 1 passed review after one blocked round and landed; the S2 plugin half and step 2b did not; confidence: high for this lane, medium as a general rule.
- **`compaction-primitives.js` is invalid JavaScript in the template and its rendered twin.** type: fact; source: `node --check` fails on both files in the closeout session; the eslink comment at `internal/eslink/corpus_test.go` line 24 says the same; confidence: high.
- **`install` differs from every other profile reader.** type: fact; source: the pins added at `32f1fdf`; confidence: high. Carried from the v0.32.0 follow-ups; not re-derived here.
- **Every path a contract slice would produce has been touched since the last tag.** type: fact; source: `git diff --name-only v0.32.0..HEAD` lists the shell-execution template, the plugin core and `internal/permconfig/tables.go`; confidence: high. It is why the cards of §16 carry no path trigger.

## 12. Contradictions (mission versus observed)

1. The steps 0–2 mission expected three commits on `83797e2`. One landed; two steps stopped by their own stop rules.
2. The mission said `internal/permission/shellguard_hook_test.go` held both plugin-rule rows and Go-layer rows. It holds plugin-rule rows only, so it was restored whole.
3. The mission called a flag-shaped word in an option's value position "data". It is denied (§2.2), deliberately: skipping the value position would make the deny depend on ripgrep's option table.
4. The mission listed the wrapped `vh-agent-harness exec .opencode/scripts/commit-gate.sh status` as a matcher false positive. It is hard-denied; the gate accepts only the direct form.
5. The stop rules of steps 2a and 2b are step-level. After step 2a stopped, the author continued with step 2b on the clean tree; the batch-stop list was not triggered. The operator was told.
6. The closeout mission expected 20 cards in the pool. There were 21.
7. The closeout mission described a rule getter replacing `RegExp.prototype.test` as a getter on `why`. At `HEAD` that variant is denied; the admission needs a getter on `re` (§5, row 19).
8. The mission's candidate for the rule-schema card named one test file. The parked work also changes the loader template and the doctor validator, so the card's file scope has four paths.
9. Two candidates were trigger-dependent in principle but got no trigger (§16.3): every path the sibling slice would produce was already touched since `v0.32.0`.

## 13. Decision log

| Date | Who | Decision | Where recorded |
|---|---|---|---|
| before S1 landed; the date is not recorded | Operator | "cả 3" — on the lane's direction; the brief and the ledger do not record which three options it selected | `[coordinator-reported]`; this row is the only durable mention |
| 2026-12-09, after the S2 stop of 05:26Z; the time is not recorded | Operator | "0-2" — carry out steps 0–2 of the plan brief only; the plugin-layer redesign and steps 3–9 are deferred | `LEDGER.md`, section S2X (local) |
| 2026-12-09 | Build | Continue with step 2b after step 2a stopped (the stop rule is step-level) | `LEDGER.md`, `tmp/sg-hardening/s2x/STATE.md` (local) |
| 2026-12-09 | Build | Stop step 2b after its sixth round, by a "final attempt" rule set after round 5, and park both steps | `S2X-2B/R5-review-result.md`, `S2B-STOP.md` (local) |
| 2026-12-10 | Operator | "closeout + cards" — write one closing checkpoint and file draft cards for the open items; docs only, no push | This file |
| 2026-12-10 | Build | The two contract-dependent cards get no path trigger: every path the contract slice would produce is already in `v0.32.0..HEAD` | This file, §16.3 |

## 14. Operator decisions pending

### 14.1 The plugin contract: A or C+

The plan brief (`tmp/agent-runs/shell-guard-next-steps/brief.md`, local; its essentials are in card `defer-shell-guard-plugin-contract-redesign`) sets out the options.

- **A** — the plugin guarantees the literal spelling of a command and nothing more. Computed arguments (a flag assembled by a substitution) are a documented residual. Robust classification lives in the Go layers, where step 1 landed.
- **C+** — risky tools are routed through `exec-ro`, and a narrow static outer grammar refuses computed arguments before the wrapper starts. C alone is not enough: a substitution runs before `exec-ro` receives its arguments.

The brief recommends C+ and names the fact that would flip that: if the operator accepts bare dynamic invocations as a residual, A is the smaller completion route. The brief also holds a draft contract paragraph (its §6) that either route would need. Steps 3–9 of the plan wait on this choice.

### 14.2 The `install` behaviour change

`install` hangs silently on a named pipe at the profile path and reads the profile through a symbolic link, where `update`, `doctor`, `diff` and `accept-platform` refuse. Whether `install` should refuse too is an operator decision (card `defer-install-non-regular-profile-entry`).

### 14.3 Resuming step 2a and step 2b

Both snapshots are complete and were verified before they were set aside. Step 2a needs its one review shape fixed before it can land (a GNU getopt model of `-y`). Step 2b can land only after 14.1, or be folded into the redesign.

### 14.4 Triggers on the new cards

None of the six cards has a mechanical trigger (§16.3). If the operator wants path triggers on them, they can be added after the next tag is cut, when "touched since the last tag" means "touched after this closeout".

## 15. Release notes owed

- **`82387d8` — exec-ro and `exec` became stricter in the deny direction for inputs the engine accepted before.** Upgraders may see commands denied that used to run without a prompt:
  - every `-o…` argument to sort (`sort -oout in` was allowed, `sort -o out in` as one quoted argument was denied only after a re-split; both are denied now);
  - an argument that starts with a dash and carries whitespace, now denied as option text (`exec-ro sort "-k 2" f`);
  - rg with `--pre` or `--hostname-bin`, at `exec-ro` and at the `exec` gate for a direct `rg` payload.

  The same commit is looser in one reviewed shape: whitespace inside one argument is data (`exec-ro git log --grep "a --output=b"` is allowed). The next migration note needs a Watch-out row for upgraders naming both.
- No migration note is owed for `83797e2`: it changes message text only.

## 16. Follow-up cards filed

### 16.1 Cards created in this closeout

All six were created with `status: draft` through the plan-state task tool. None has been promoted.

| Card id | Short title | Merged candidates | File scope | Blocker or reason | Whitelist tag |
|---|---|---|---|---|---|
| `defer-execro-classifier-write-exec-forms` | exec-ro classifier admits write and execution forms | Parked step 2a; `uniq IN OUT`; `date -s`; `sed --sandbox -ni`; `sed --in-plac=.bak`; `sort --compress-program`; `sort -T`; `git grep --open=` | `internal/execro/classifier.go`, `internal/execro/classifier_test.go` | New deny rules need an operator-authorized slice; the 0-2 scope is closed | `operator-reserved-signoff` |
| `defer-shell-guard-rule-schema-fail-closed` | A malformed rule file must fail closed with a named message | Parked step 2b; the two rule-admission paths of §5 rows 18–19; the doctor validator | `templates/core/.opencode/plugins/shell-guard-core.js`, `templates/core/.opencode/repo-configs/forbidden-patterns.js`, `internal/permission/shellguard_hook_test.go`, `internal/schema/forbidden_patterns.go` | Blocked on the accepted plugin contract | `blocked-on-sibling-slice` |
| `defer-shell-guard-plugin-contract-redesign` | Decide what the plugin guarantees and redesign on that contract | The parked S2 plugin half; plan steps 3 and 4; the unanchored inspector carve-out; the stale claim in the safety-classifier prompt; the wrapper's grant-naming suffix on a lock-out | `templates/core/.opencode/plugins/shell-guard-core.js`, `templates/core/.opencode/repo-configs/forbidden-patterns.core.js`, `templates/core/.opencode/plugins/shell-guard.js`, `templates/sys-prompts/auto-gate-harness-context.md`, `internal/permconfig/tables.go` | Operator choice A or C+ | `operator-reserved-signoff` |
| `defer-readonly-widening-s6` | Read-only widening (S6) | `git describe`, `git for-each-ref`, `git tag --list`, `sha256sum`, `cmp`, `diff -q`, `which`, `stat`, `bash -n`; the sed notice wording | `internal/permconfig/tables.go`, `internal/execro/classifier.go`, `internal/execro/classifier_test.go` | Deferred by the operator; follows the contract | `blocked-on-sibling-slice` |
| `defer-install-non-regular-profile-entry` | `install` over a non-regular profile entry | The v0.32.0 follow-up 5.1 | `internal/cli/install.go`, `internal/cli/profile.go`, `internal/cli/profile_live_entry_test.go` | Behaviour change; operator decision | `operator-reserved-signoff` |
| `defer-compaction-primitives-invalid-js` | `compaction-primitives.js` line 18 is invalid JavaScript | The S1 follow-up ("carded separately", but no card existed) | `templates/core/.opencode/plugins/compaction-primitives.js`, `internal/eslink/corpus_test.go` | Needs a code slice; this closeout is docs only | `operator-reserved-signoff` |

### 16.2 Declined, or carried without a card

- **A separate card for the release note of `82387d8`.** No approved trigger predicate can express "before the next release ceremony" (`path_touched(<path>)` and `after_tag(<tag>)` are the only two the checker parses). The note is carried in §15 and in the notes of `defer-execro-classifier-write-exec-forms`.
- **`scoped-project-engine-allow-seam` was left as it is.** It studies a project-declared engine-allow seam, which is a different question from the plugin's own guarantee, so the new contract card is not a duplicate. The two are adjacent (both would edit `shell-guard-core.js`); the new card says so, and whichever is picked up first must re-read the other.
- **A live-session proof of the step 1 deny (the one deferred finding of this file's own review).** Before anyone claims that the deny works inside a live OpenCode session, a receipt bound to a revision must show which binary the session ran and the denial observed through the real invocation path. It gets no card: it has no code file scope, and it is a condition on a claim that nobody has made. It is carried in §7 and §9.

### 16.3 Triggers

The trigger checker (`vh-agent-harness defer-triggers`, run in the closeout session; promoter mode, never blocking) lists all six new cards as `no-machine-trigger`. That is deliberate. The conditions are operator decisions (four cards) or the landing of the contract slice (two cards), and every path that slice would produce — `templates/core/docs/ai/shell-execution.md`, `templates/core/.opencode/plugins/shell-guard-core.js`, `internal/permconfig/tables.go` — is already in `v0.32.0..HEAD`, so a `path_touched` trigger would have read as fired at creation. A first version of the two contract-dependent cards carried such a trigger; the checker reported both `READY` at once, and the trigger lines were replaced by an explicit no-trigger statement and a manual condition. The manual condition of each card is in its notes.

The pool held 26 cards at 12:53Z on 2026-12-10: 25 `draft` and 1 `working`. The six cards of this closeout are among the 25. This closeout changed no pre-existing card. The `working` one, `defer-embed-test-followups-examples-coverage`, was moved to `ready` and then to `working` by another session during the closeout (its last update is at 12:45:22Z); it is not part of this lane, and the pool may have changed again since.

## 17. State at close

Before this file's own review: `HEAD` was `82387d8`, ten commits ahead of `origin/main`; the commit gate was free; the must-deny cases had passed on the clean working tree and the live bridge on a clean export of that commit (§6). The working tree held this file and files that another session is editing (a growing set: files under `internal/cli/`, and later `README.agent.md`). Those files are not part of this commit and were not touched, moved or reviewed. At the start of the closeout session the tree had been empty. Nothing was pushed and no tag was cut by this lane. No code, template or configuration file was changed by the closeout.

### 17.1 Motivation check (advisory)

The lane set out to make the shell-guard's guarantees explicit and to close the holes the study had recorded. It is partly satisfied, and then parked. The Go layers now deny what they can decide on the real arguments (rg's program-executing flags), and the documents say what the engine does. The plugin-level holes are open (§5), and the question the reviews kept returning to — what the plugin guarantees — has no accepted answer yet. The lane is parked on that decision, not closed.
