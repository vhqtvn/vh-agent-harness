---
name: debugging-loop
description: "Debug existing bugs or failures: build a deterministic red signal FIRST, then reproduce, minimise, fix, regression-test; includes the downgrade-to-human handoff when red is unavailable, and a re-ground/reframe pass for mid-work goal drift."
compatibility: opencode
---

# Debugging Loop

Fix an EXISTING bug by building a red signal BEFORE theorizing. Deterministic
red is the ONLY signal an agent iterates on. The loop:

**build-red → reproduce → minimise → hypothesise → instrument → fix →
regression-test → cleanup + post-mortem.**

For NEW behavior, use `tdd-loop` — there, red drives design; here, red localizes
fault.

## Loop

0. **Localize (step 0, absence-contract).**
   Find the contracted localization artifact (e.g. `<repo>-debugging-loops.md`)
   carrying this repo's failing-test shapes, API endpoints, e2e chains, and repro
   recipes. **No localization file → construct it with the user before
   debugging**; this is step 0, not a failure. Authority-honesty rule: cite only
   endpoints, paths, and recipes that `ls`/glob actually find in the current
   repo; never aspirational names.
   Completion: a localization file exists and every cited target is verifiable
   in-repo.
   See `references/red-signal-recipes.md`.

1. **Build the red signal FIRST (the keystone).**
   A tight, deterministic, agent-runnable pass/fail that goes RED on THIS bug —
   built BEFORE reading code to theorize. If bounded reproduction cannot yield
   one, stop and go to the **Downgrade** section below; do not paper over the gap
   by theorizing.
   Completion: ONE named, already-runnable command or procedure that is
   red-capable + deterministic + fast + agent-runnable.
   See `references/red-signal-recipes.md`.

2. **Reproduce.**
   Run the red signal; confirm it fails for the reported reason.
   Completion: the red signal fails on demand, deterministically.

3. **Minimise.**
   Shrink the red signal to the smallest input or range that still goes red.
   Completion: the minimized case is recorded and still red.

4. **Hypothesise.**
   Generate 3–5 ranked falsifiable hypotheses.
   Completion: hypotheses are ranked by likelihood and each names the one
   observation that would falsify it.

5. **Instrument.**
   Add ONE probe for ONE variable that distinguishes the top hypothesis.
   Completion: one instrumentation point is added, capturing one variable.

6. **Fix.**
   Apply the smallest change that turns the probe's prediction green AND the red
   signal green.
   Completion: the red signal is green and the instrumentation agrees with the
   fix.

7. **Regression-test + cleanup + post-mortem.**
   Add a regression test that would catch this bug returning; remove
   instrumentation and scratch; write a 3-line post-mortem — root cause (one
   line) / why the red signal caught it (one line) / one preventive change (one
   line).
   Completion: regression test in-slice, scratch removed, post-mortem recorded.

## Downgrade when deterministic red is unavailable

Decision 2C. Deterministic red is the ONLY signal an agent iterates on. If
bounded reproduction at step 1 cannot yield one, declare an explicit DOWNGRADE
labeled `human-observed | non-deterministic | not agent-runnable`. Guardrails
(load-bearing — elaboration in `references/downgrade-protocol.md`, the rules
themselves live here):

- A human observation is NEVER promoted to an agent-owned deterministic
  red/green gate.
- Do not continue theorizing as though the agent owns the loop after the
  downgrade.
- Use `diagnostics-export` to package the human handoff (environment, logs,
  traces, repro attempts, safe-to-share observations). Completion: a diagnostics
  bundle identifies what was tried, what a human must observe, and the next
  observation request.
- Use `bgshell-job` ONLY for long-running NON-GPU shell probes (e.g. 50× serial
  reproduction, repeated CLI metric sampling) that outlive one shell call.
  Explicitly NOT for GPU/thermal/compositor/WebGL/visual-observation profiling.
- After the labeled handoff, END the agent-owned debugging loop for that signal;
  do not simulate iteration on an unverifiable signal.

The escape is a deliberate, disclosed downgrade — NOT a silent exclusion, NOT a
second co-equal loop.

## Re-ground and reframe (when the work drifts from the outcome)

`AGENTS.md` → "Re-ground when the work drifts (mid-work)" carries the
always-on trigger; this section is the pass itself. It applies to any kind of
work, not only debugging. The failure it guards against: the approach is
locally reasonable at every step — tests pass, progress is visible — while the
work is now about a sub-problem the approach created, not about the outcome
the requester asked for. The pass is meant to be brief and to run inside the
current step; it does not restart the loop.

1. **Write the four lines** into whatever records the work:
   - **Outcome wanted** — the requester's words, not your translation.
   - **Approach in use** — what you are actually building or fixing.
   - **The approach's assumptions** — what must be true for it to work,
     including every constraint YOU added for planning, testing, or evaluation
     convenience. Mark those `self-added`; they are the cheapest to drop.
   - **Stake** — what the requester gains or loses if this approach stays.
2. **Check importance before depth.** Is this sub-problem still on the path to
   the outcome, or is it being solved well only because it is in front of you?
   A sub-problem that the approach created (not the outcome) is a candidate to
   dissolve, not to perfect.
3. **Take one very concrete case** — a single real input, a single failing
   call — and keep the wanted result for that case concrete: write the output
   you want by hand before touching code.
4. **Reframe by relaxing relations that are not actually necessary.** For each
   relation the design forces between parts, ask WHY it must hold and WHO
   observes it. If a consumer only reads a few properties, a shared
   representation may not be needed at all: change the consumer or the
   boundary and the requirement disappears, which opens solutions outside the
   previous search space. Try one or two moves before going deeper:
   - change the representation of the data;
   - change the decomposition — which part owns which responsibility;
   - change how you observe or measure (a different signal can move the
     problem);
   - find the smallest counterexample to the current belief;
   - find a stronger invariant that removes the special cases;
   - combine two techniques instead of evaluating each alone;
   - build a small tool that makes the problem visible;
   - redesign from scratch with what the last rounds just taught you.

   One worked example of asking who observes the relation: a cache whose
   invalidation kept growing dissolved when its consumer read the input once
   per unit of work — the consumer needed one consistent version per unit,
   not freshness on every lookup. The hard sub-problem existed only because
   nobody had asked who actually observes the relation.
5. **Re-derive before re-committing.** Re-read the requirement and the
   measurement; run the smallest experiment that could falsify the new framing.
   If it holds, update the plan and the four lines and continue; if not, record
   why and take the next move.

Limits that are not negotiable:

- **Never silently weaken, narrow, or re-time a stated requirement to look
  solved.** If the new framing changes what a requirement means — a different
  unit, granularity, freshness, or scope — put the four lines to the requester
  and ask before building on it.
- **Separate who speaks.** A request from the requester is binding on the
  approach: drop what they name and keep the outcome it served unless they
  change that too. A suggestion from a reviewer or a subagent is a candidate to
  weigh against the outcome: measure it, accept or decline with the reason, and
  attribute it.
- **No ceremony on trivial work**, or while the approach is meeting the
  outcome — the pass is a tool, not a rite.
- **The pass informs; it never authorizes.** Any transition still goes through
  the normal gates.

## When not to use

- new behavior with no bug → `tdd-loop`
- the signal is already a clean deterministic red you fully understand → apply
  the fix and add the regression test; skip the ceremony
- deterministic red is genuinely unavailable and the handoff is sent → the loop
  ENDS at the downgrade; do not keep iterating
- the re-ground pass is not for a trivial request or an approach that is
  meeting the outcome — do not manufacture four lines to look diligent

## References

- `references/red-signal-recipes.md` — constructing a deterministic red signal,
  the red-capable + deterministic + fast + agent-runnable checklist, and
  red-signal anti-patterns (flaky, slow, requires-interactive).
- `references/downgrade-protocol.md` — the downgrade/handoff protocol in full:
  label taxonomy, when-to-downgrade decision examples, diagnostics-export
  packaging, and the bgshell-job boundary. The guardrails themselves live above.
