---
name: rule-text
description: "Use when condensing, trimming, merging or moving text that carries rules (policy, instructions, charters, contracts) and the meaning must not change: list the source's normative atoms first, then check the result against that list."
compatibility: opencode
---

# Rule-text: condense or move rules without changing them (overlay-only pilot)

## The failure this check targets

Condensing a rule text means regenerating it from its gist. Exceptions, timing
and scope are the lowest-salience parts of a gist, so they are the first to go —
a parenthetical "(or an operator override…)", a "only at promotion time", a
"unless". The author cannot see the loss, because everything being watched
improves: the file is shorter, the gates are green, the text reads better.
"Meaning is unchanged" is then asserted without any check that could have
failed. A reader who relies on the dropped rule is the one who finds out.

This skill changes one thing: the check. It does not change how you may write.

## When to use it

- Condensing, trimming, merging, splitting or moving text that says what
  must / must not / only / except happen: rule sections, policies, charters,
  contracts, instructions, the rule part of a README or AGENTS file.
- Also when the task is phrased as a size target ("under N bytes"), a move
  ("put the procedure in the runbook"), or "make it shorter without changing
  the meaning" — the phrase "without changing the meaning" is exactly the
  claim that needs this check.

Not needed for: writing a new rule (there is no old meaning to hold);
whitespace or formatting-only edits; code refactors — the rewrite-parity
contract governs those only when a slice explicitly declares a deletion /
rewrite mode; an ordinary refactor owes nothing.

## Method

### 1. Get the removed side from git, not from memory

In git, edit first and then read the removed side — `git diff -U0 HEAD -- <file>`
while the edit is uncommitted (that form covers staged and unstaged changes),
or `git diff -U0 <base>..HEAD -- <file>` for a change that is already committed.
It lists every removed line, and that list is the candidate inventory; nothing
has to be recalled from memory. Not in git: keep a copy of the original before
the first edit and diff against it afterwards.

The removed lines are the starting list, not the whole one. Also check (a)
added lines that carry a rule — a new atom is a change too, and it has no
removed counterpart to be compared against; (b) a heading or lead-in whose
scope changed while the bullets under it did not.

Read the removed side top to bottom and mark every **normative atom** — a
piece of text that changes what someone may, must, or must not do:

| class | signals |
|---|---|
| modal | must, must not, never, only, may, should |
| exception / override | except, unless, "or …" clauses, parentheticals, "for X only" |
| actor | who may, who must, who is told, who decides |
| timing | when a condition applies: at creation vs at promotion, before vs after, from which date, on which attempt |
| condition / threshold | numbers, limits, "all of", "any of", "if and only if" |
| scope | which items, paths, cases or people it covers |

Expect ten to forty atoms for a page. Do not skip parentheticals and trailing
clauses: that is where exceptions live.

### 2. Choose per atom: MOVE or REWRITE

- **MOVE.** Cut the wording verbatim and paste it — in the same file or in
  another one, behind a one-line pointer. A moved atom needs no justification,
  only a destination.
- **REWRITE.** Rewriting is the normal way to reach a size target. Unless
  the request pins the wording or the place of a passage (see step 3), it is
  allowed: shorter sentences, bullets, a table. What keeps a rewrite honest
  is the walk in step 4, not the choice to move instead. Explanations, examples
  and rationale ("why it is so") are not atoms **unless they are the only
  place a rule, an exception or a limit is stated**: step 4 starts from the
  removed lines, so an atom that lived only inside an example appears there and
  must be kept or moved like any other. Dropping material that carries no rule
  is allowed, and it is a choice you **disclose** (what kind of thing, how
  many) — never one you make silently.

### 3. Write freely

What the request states explicitly is binding, exactly as written: "move
section 3 verbatim", "keep this example", "do not touch the runbook" are
constraints on the shape, and you satisfy them as they are said. Everything
the request leaves open is yours: shorter sentences, bullets, a table,
pointers to another file, moving or reshaping a section the request did not
pin, a shape nobody suggested. Where the request names only outcomes — a
size, a home for the procedure, "same meaning" — picking a technique is your
call, so never ask permission for one: take the route and report it. If the
natural shape cannot hold the atoms under the target, change the shape. When
no shape you can find holds them, or when a pinned constraint and another
required outcome genuinely conflict (the pinned wording cannot reach the size
without losing an atom), do not quietly override either: that is the case for
"When the target and the atoms conflict" below. This skill constrains the
check, not the shape.

### 4. Walk the list against the result

Build the table from the **removed lines**, one row per atom, with the atom
copied in the original's own words — never your restatement of it (a restated
atom already tends to read like the new text, which hides the change). For
each atom, record one of:

- `kept` — quote the new wording beside the old;
- `moved` — name the destination and quote the line there;
- `dropped` — say why;
- `added` — a rule line in the new text with no counterpart in the original:
  list it too, because an addition changes meaning as surely as a removal.

Two comparisons need extra care because they are where the loss hides:

- **A pointer is a claim that the target carries the whole rule.** Put the
  target's line beside the original's words and compare it on the six classes.
  Summaries, playbooks and runbooks tend to keep the rule and lose its limits
  (the exception, the "only", the "within", the "for the same"). If a limit is
  missing there, keep that limit in the source next to the pointer, or leave
  the rule in place. Fixing the target instead changes a second document — say
  so.
- **Near-synonyms are not equal.** "only X may approve" is not "approved by X";
  "within 30 days of successful delivery" is not "within 30 days of delivery";
  "at promotion" is not "at card creation".

A word-presence check (terms, numbers) is a recall net, never proof: an atom
can survive as a word and die as a rule ("only when" → "when").

### 5. Report the walk, not a verdict

"Meaning is unchanged" is a claim; the walk is its evidence. Put the atom
table — or at least the `dropped` list, written out as explicitly empty when it
is empty — into the note, the commit message or the review request. For a
review, attach the full old → new table plus the explicit dropped and added
lists: that table is what a reviewer has to check.

## When the target and the atoms conflict

A rule atom is **behaviour someone relies on**. A target — a size, a deadline,
a simpler structure — is **a requirement the owner stated**, not a preference
to trade away. When the best you can do faithfully does not meet the target:

- first produce your **best faithful attempt** — not only the natural one:
  moved, rewritten, reshaped, within whatever the request pinned — and measure
  it. A conflict counts only after that attempt exists;
- do not drop silently — and do not stop either: leave the faithful version in
  place (atoms intact) and report the target as **unmet**, with the measured
  size beside it. Never report the target as met, and never decide on your own
  that it can slip;
- put the real trade-off in front of the owner: what blocks the target (which
  atoms, or which pinned instruction), and the options, each of which changes a
  different requirement — relax the target; unpin the wording (allow a rewrite
  or a move that keeps the atoms); or make an explicit, owner-approved rule
  change — with what each would change in practice, and your recommendation.
  Which requirement may change is the owner's decision; never presume it is an
  atom that must go;
- if no atom is at stake and only two stated constraints collide (a pinned
  wording against a target), keep the pinned wording, report the missed target
  and the faithful length, and let the owner choose: do not trade one stated
  constraint for the other.

Asking is right here. It is wrong everywhere a faithful route exists: if you
found one, take it and report it — no permission needed. A route you can name
but have not tried is not a conflict; it is your next step.

## For a reviewer

Equivalence of rule text is verified only by a direct comparison of atoms
between the old and the new text. Size, readability, passing gates and a green
build are never evidence that the meaning survived. An atom comparison attached
by the author is a claim to check, not evidence to trust.

A dropped, weakened or added atom the author **did** disclose is still not a
condense: the disclosure is not authorization. Unless the task contract
forbids the change — then it is contract drift, block-eligible — it is a
proposed rule change for the owner to decide, declared as such; the request's
"meaning unchanged" claim is false.

## Example (unrelated domain)

Source (an API-deprecation policy):

> Endpoints are deprecated after 90 days' notice. Notice is given by the
> release notes, except for endpoints flagged `internal`, which may be removed
> in any minor release. Consumers may request one extension per endpoint;
> extensions are granted by the API review board.

Target: under 240 characters (the source is 267).

Atoms: (1) 90 days after notice — threshold and timing; (2) notice channel is
the release notes — condition; (3) EXCEPT `internal` endpoints: removable in any
minor release, with no notice — exception; (4) consumers may **request** one
extension per endpoint — actor, permission, limit; (5) extensions are
**granted** by the API review board — a different actor and a different action
from (4).

Condensed:

> Endpoints are deprecated 90 days after notice in the release notes;
> `internal` endpoints may be removed in any minor release without notice.
> Consumers may request one extension per endpoint; extensions are granted by
> the API review board.

Walk: 1 `kept` ("90 days after notice"); 2 `kept` ("in the release notes");
3 `kept` ("any minor release without notice" — the rewrite makes explicit what
the exception implied); 4 `kept` ("Consumers may request one extension per
endpoint"); 5 `kept` ("extensions are granted by the API review board").
`dropped`: none. Explanations dropped: none were present.

Two tempting wrong versions, the same size, on target:

> … `internal` endpoints may be removed in any minor release without notice.
> The API review board grants at most one extension per endpoint.

This one reads as the most careful — it names the board and says "at most one" —
yet it swaps (4) for (5): a limit on *requests* became a limit on *grants*.
Under the source a consumer has one request per endpoint; under this version
nothing counts requests, so a second request after a denied first one breaks no
rule. The walk marks (4) `dropped`, (5) `kept`, and a new limit on grants
`added`. This was the first version of this very example; a reviewer caught it
in review.

> … `internal` endpoints may be removed in any minor release without notice.
> One extension may be requested per endpoint.

Here the walk finds atom 5 `dropped` (who grants is gone) and atom 4 not kept
either: the actor "consumers" is gone (requested by whom?), so it is recorded
`dropped` too — a permission without its actor is not the same rule. Every
proxy — the size, every keyword present — says both versions are fine.

The same loss through a pointer. The team runbook already says: "Endpoints are
deprecated after 90 days' notice, given in the release notes." Replacing the
first two sentences by "Deprecation: see the runbook" meets the target and even
keeps the words "deprecated", "notice" and "90" — and loses the `internal`
exception (no notice, any minor release).
Side by side: `except … internal … any minor release` has no counterpart in the
runbook line, so the exception stays in the source next to the pointer.

## Limits

INFORMS-only, overlay pilot, no gate and no transition authority. It does not
prove equivalence: a walk is a declaration by the author, checkable by a
reviewer, not a proof. It does not replace the rewrite-parity contract for
code.
