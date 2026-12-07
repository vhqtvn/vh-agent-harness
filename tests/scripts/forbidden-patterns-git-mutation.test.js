// JS-layer shell-guard regression test for the `git-mutation-bypass` rule's
// GIT_MUTATION_RE trailing boundary.
//
// CRUX (perm-allowlist feature, blocked by commit-gate): the regex previously
// ended in `\b`. Because `-` is non-`\w`, `\b` fires at the `merge`→`-`
// boundary, so `git merge-base HEAD HEAD` matched `git merge` + `\b` and was
// DENIED by shell-guard — killing the read-only `git merge-base` allowlist
// entry (tables.go git_readonly) dead-on-arrival. `git rev-list` was unaffected
// (no mutation verb prefixes it).
//
// The fix changed the trailing boundary to a hyphen-aware negative lookahead
// `(?![\w-])`. This test locks BOTH directions of that boundary against the REAL
// rule object (the `git-mutation-bypass` entry of FORBIDDEN_PATTERNS), using the
// SAME deny decision shell-guard applies (`re.test(cmd) && !(allowIf &&
// allowIf.test(cmd))`). It imports the TEMPLATE source-of-truth (matching the
// check-defer-triggers.test.js convention) so a stale rendered .opencode/ copy
// can never shadow the template under test.
//
// Run:  vh-agent-harness exec node --test tests/scripts/forbidden-patterns-git-mutation.test.js
//       (or: node --test tests/scripts/forbidden-patterns-git-mutation.test.js)

import { test } from "node:test";
import assert from "node:assert/strict";
import { dirname, join } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const __dirname = dirname(fileURLToPath(import.meta.url));
const CORE = join(__dirname, "..", "..", "templates", "core", ".opencode", "repo-configs", "forbidden-patterns.core.js");

const mod = await import(pathToFileURL(CORE).href);
const RULE = mod.FORBIDDEN_PATTERNS.find((r) => r.id === "git-mutation-bypass");
assert.ok(RULE, "git-mutation-bypass rule must exist in FORBIDDEN_PATTERNS");
assert.ok(RULE.re instanceof RegExp, "rule.re must be a RegExp");
assert.ok(RULE.allowIf instanceof RegExp, "rule.allowIf must be a RegExp");

// Replicates shell-guard's denyByForbiddenPatterns decision exactly:
//   if re.test(cmd) AND NOT (allowIf && allowIf.test(cmd)) -> DENY.
function isDenied(cmd) {
    if (!RULE.re.test(cmd)) return false;
    if (RULE.allowIf && RULE.allowIf.test(cmd)) return false;
    return true;
}

// --- ALLOW: read-only verbs that must NOT be flagged as git mutations ---------
//
// These are the allowlist entries the perm-allowlist feature added. They MUST
// pass shell-guard's mutation backstop. `git merge-base` is the regression that
// was broken by the `\b` boundary; the rest are sibling read-only verbs.
test("git-mutation-bypass does NOT deny read-only merge-base / rev-list forms", () => {
    const allow = [
        "git merge-base HEAD HEAD",
        "git merge-base --is-ancestor A B",
        "git merge-base origin/main HEAD",
        "git rev-list HEAD",
        "git rev-list --count A..B",
        "git rev-list HEAD ^origin/main",
        // sibling read-only verbs (never mutation verbs) — sanity
        "git log",
        "git diff",
        "git show HEAD",
    ];
    for (const cmd of allow) {
        assert.equal(isDenied(cmd), false, `should NOT be denied: ${cmd}`);
    }
});

// --- DENY: bare mutation verbs + separator-followed mutations ----------------
//
// Every GitMutationVerb must STILL be denied. The separator-followed cases
// (`git merge;echo done`, `git merge&&git push`, `git merge|cat`) are the hole
// that `(?=\s|$)` would have opened; they lock that the chosen boundary is the
// hyphen-aware `(?![\w-])`, not the whitespace/EOL lookahead.
test("git-mutation-bypass STILL denies every bare mutation verb + separators", () => {
    const deny = [
        "git merge feature",
        "git merge",            // bare verb at EOL
        "git merge;echo done",  // statement separator — must stay denied
        "git merge&&git push",  // && separator
        "git merge|cat",        // pipe separator
        "git tag v1",
        "git reset --hard",
        "git checkout feature",
        "git commit -m x",
        "git push origin main",
        "git add -A",
        "git rebase main",
        "git stash",
        "git branch -d x",
        "git restore x",
        "git revert HEAD",
        "git clean -fd",
        "git rm x",
        "git mv a b",
        "git am x.patch",
        "git apply x.patch",
        "git switch feature",
    ];
    for (const cmd of deny) {
        assert.equal(isDenied(cmd), true, `should be DENIED: ${cmd}`);
    }
});

// --- DENY: hyphenated MUTATION verbs stay denied ------------------------------
//
// The hyphen-aware boundary must NOT over-correct: hyphenated verbs that ARE in
// GitMutationVerbs (commit-tree, cherry-pick, update-ref) are STILL denied,
// because the alternation matches the full hyphenated token first and then the
// boundary sees the following whitespace. This is the dual of the merge-base
// allow case (merge-base is NOT a mutation verb, so it is allowed).
test("git-mutation-bypass STILL denies hyphenated mutation verbs (commit-tree / cherry-pick / update-ref)", () => {
    const deny = [
        "git commit-tree HEAD^{tree}",
        "git cherry-pick abc123",
        "git update-ref refs/heads/x y",
    ];
    for (const cmd of deny) {
        assert.equal(isDenied(cmd), true, `hyphenated mutation verb should be DENIED: ${cmd}`);
    }
});

// --- DENY: hyphenated mutating PLUMBING sharing a mutation-verb prefix -------
//
// CRUX (F1 regression lock): switching the trailing boundary from `\b` to the
// hyphen-aware `(?![\w-])` (to fix the merge-base false-deny) ALSO removed the
// INCIDENTAL denial of hyphenated mutating plumbing whose first token is a
// mutation verb (e.g. `git merge-file`, `git checkout-index`). The old `\b`
// fired at the `verb`→`-` boundary and denied them; the new boundary refuses to
// match a verb followed by `-`, so `git merge` no longer catches `git
// merge-file`. The fix is to list every such hyphenated mutating plumbing as a
// FULL token in GitMutationVerbs (tables.go). This test locks that EACH one is
// denied, so the boundary change can never re-open a plumbing hole.
//
// Enumerated via a `git --exec-path` binary sweep + `git help -a`. Read-only
// `git merge-base` is deliberately NOT in this deny set (it is allowlisted in
// git_readonly and asserted ALLOW above).
test("git-mutation-bypass denies hyphenated mutating plumbing sharing a mutation-verb prefix", () => {
    const deny = [
        // checkout prefix — index→working-tree writes
        "git checkout-index --all",
        "git checkout-index -f -a",
        "git checkout--worker --prefix=.", // parallel-checkout worker
        // commit prefix — writes commit-graph
        "git commit-graph write",
        // merge prefix (excl. read-only merge-base) — merge-strategy helpers / file merge
        "git merge-file base ours theirs",
        "git merge-index",
        "git merge-octopus br1 br2 br3",
        "git merge-one-file",
        "git merge-ours br",
        "git merge-recursive base -- head remote",
        "git merge-resolve base -- head remote",
        "git merge-subtree base -- head remote",
        "git merge-tree --write-tree A B", // --write-tree writes tree objects
        // add prefix — interactive staging backend (git add -i/-p)
        "git add--interactive",
        // update prefix (separate from update-ref) — index entry mutation
        "git update-index --add x",
        "git update-index --cacheinfo 100644 sha path",
    ];
    for (const cmd of deny) {
        assert.equal(isDenied(cmd), true, `hyphenated mutating plumbing should be DENIED: ${cmd}`);
    }
});

// --- ALLOW (regression): the hyphenated plumbing fix must NOT re-deny ---------
// read-only merge-base. Locks that adding `merge-*` tokens to GitMutationVerbs
// did not accidentally include `merge-base`.
test("git-mutation-bypass STILL allows read-only merge-base after the plumbing sweep", () => {
    const allow = [
        "git merge-base HEAD HEAD",
        "git merge-base --is-ancestor A B",
        "git --no-pager merge-base HEAD HEAD",
    ];
    for (const cmd of allow) {
        assert.equal(isDenied(cmd), false, `read-only merge-base must stay ALLOWED: ${cmd}`);
    }
});

// ============================================================================
// R8 — bare read-only list forms and exec-ro search patterns (narrowing matrix)
// ============================================================================
//
// `tag` and `worktree` are mutation verbs (`git tag <name>`, `git worktree
// add`), so the verb-granular GIT_MUTATION_RE also caught their read-only LIST
// forms. In git itself `-l`/`--list` selects list mode for `tag` (one of its
// mutually exclusive command modes), and `list` is a subcommand of `git
// worktree`, so these forms can only list. Two alternatives of
// ALLOW_IF_GIT_MUTATION narrow the rule:
//
//   alt-D — the BARE list form, and nothing else: the WHOLE command must be
//   `git tag -l|--list [options] [patterns]` or `git worktree list [options]`
//   under a closed grammar (no wrapper, no env-var prefix, no global flag, no
//   free-form option value, patterns from a closed alphabet, bare or quoted),
//   with ANY operator and ANY `<`/`>` anywhere refusing the carve-out. A
//   wrapped list form is NOT carved out: the binary refuses it before the JS
//   gate anyway, so carving it out would add surface and release nothing.
//
//   alt-C — a grep for a mutation phrase behind the read-only wrapper
//   `vh-agent-harness exec-ro`, which the inspector alternative (alt-B) does
//   not admit. A CLOSED TOKEN GRAMMAR, not a denylist: the wrapper exactly,
//   `grep` ONLY — never `rg`: it runs programs through `--pre` and reads a
//   configuration file named by the inherited environment, which a grammar
//   over the command string cannot close — then read-only options from a
//   fixed list, at least one QUOTED token that CONTAINS the mutation words
//   (the pattern; options may precede it, path operands only follow it),
//   and further tokens up to the end of the command; whitespace is a
//   space or a tab only; ANY
//   `<`/`>` anywhere refuses it. A quoted token never starts with a dash, so
//   after the shell removes the quotes the tool sees a pattern or a path,
//   never an option; an option must be an unquoted token from the fixed
//   lists. Every `rg` spelling in the deny matrix — plain, with
//   `--no-config`, with a quote-spliced `--pre`, with a fully quoted one —
//   stays DENIED.
//
// These tests use the SAME deny decision as above (rule level). The deny
// matrices are the proof that the narrowing released no real mutation; they
// include the shapes an adversarial review of the first cut of this change
// constructed at rule level (glued fd-redirects, quoted option words). The
// shapes that live one layer up — a list-shaped first leg in front of a
// wrapped mutation behind a global flag — are pinned at engine level by the
// live bridge test in internal/permission.

// --- ALLOW: bare read-only LIST forms of two mutation verbs -------------------
test("git-mutation-bypass does NOT deny bare read-only list forms (tag -l/--list, worktree list)", () => {
    const allow = [
        "git tag --list",
        "git tag -l",
        "git tag -l 'v0.3*'",
        'git tag -l "v0.3*"',
        "git tag -l v0.3*",
        "git tag -l --ignore-case V0.3*",
        "git tag -l -n5 'v0.*'",
        "git tag --list -i -n",
        "git tag -l refs/tags/v0.32*",
        "git tag -l release-?",
        "git worktree list",
        "git worktree list --porcelain",
        "git worktree list -v -z",
        "git worktree list --verbose",
    ];
    for (const cmd of allow) {
        assert.equal(isDenied(cmd), false, `bare read-only list form must NOT be denied: ${cmd}`);
    }
});

// --- ALLOW: quoted search patterns mentioning a mutation verb ----------------
test("git-mutation-bypass does NOT deny quoted search patterns that mention a mutation verb", () => {
    const allow = [
        'grep -n "git push" README.agent.md',
        'rg -n "git push" docs',
        'echo "never run git push here"',
        'vh-agent-harness exec grep -n "git push" README.agent.md',
        'vh-agent-harness exec-ro grep -n "git push" README.agent.md',
        'vh-agent-harness exec-ro grep -rn "git push" docs',
        "git describe --tags --always",
        "git for-each-ref refs/tags",
        // alt-C's closed token grammar: the common read-only spellings
        "vh-agent-harness exec-ro grep -n 'git push' README.agent.md",
        'vh-agent-harness exec-ro grep "git push" README.agent.md',
        'vh-agent-harness exec-ro grep -rn "git push" docs/',
        'vh-agent-harness exec-ro grep -n -F "git push" README.agent.md',
        'vh-agent-harness exec-ro grep -n -e "git push" README.agent.md',
        'vh-agent-harness exec-ro grep --line-number --fixed-strings "git push" README.agent.md',
        'vh-agent-harness exec-ro grep -n -F "git push" README.agent.md docs/ai',
        'vh-agent-harness exec-ro grep -c "git commit" internal/cli/install.go',
        'vh-agent-harness exec-ro grep -n -e "git push" -e "git reset" README.agent.md',
        'vh-agent-harness exec-ro -- grep -n "git push" README.agent.md',
        'vh-agent-harness exec-ro grep -rn "git push" .',
        'vh-agent-harness exec-ro grep -q "git push" README.agent.md',
        'vh-agent-harness exec-ro grep -n "git push"',
        'vh-agent-harness exec-ro grep -niH "Git Push" README.agent.md',
        'vh-agent-harness exec-ro grep --no-filename -n "git push" internal/cli',
        // `rg` behind exec-ro is NOT admitted (see alt-C above); its spellings
        // sit in the deny matrix
        // a quoted PATTERN or PATH that starts with a letter stays allowed,
        // even when an option-looking word sits INSIDE the quotes
        'vh-agent-harness exec-ro grep -n "use --no-verify with git push" README.agent.md',
        'vh-agent-harness exec-ro grep -n "git push" "docs/ai/shell-execution.md"',
    ];
    for (const cmd of allow) {
        assert.equal(isDenied(cmd), false, `search pattern / read-only query must NOT be denied: ${cmd}`);
    }
});

// --- DENY: the real-mutation matrix, unchanged by the narrowing --------------
test("git-mutation-bypass STILL denies every real mutation (R8 matrix)", () => {
    const deny = [
        // direct mutations
        "git push",
        "git push origin main",
        "git commit -m x",
        "git reset --hard",
        "git tag -a v1 -m x",
        "git tag -s v1",
        "git tag v1",
        "git tag -d v1",
        "git tag -f v1",
        "git add -A",
        "git add README.agent.md",
        // mutation behind a prefix env assignment
        "FOO=bar git commit -m x",
        "FOO=bar git push origin main",
        // behind every wrapper / executor form
        "vh-agent-harness exec git push origin main",
        "vh-agent-harness exec-ro git worktree add ../x",
        "vh-agent-harness exec bash -c 'git commit -m x'",
        "command git commit -m x",
        // wrapped LIST forms are not carved out: they stay denied, as before
        "vh-agent-harness exec git tag --list",
        "vh-agent-harness exec-ro git tag --list",
        "vh-agent-harness exec-ro git worktree list",
        // chained after a harmless leg (chain-guard)
        "echo x && git push",
        "echo x; git push",
        "echo x\ngit commit -m y",
        // chained after the bare list forms this narrowing allows
        "git tag -l; git tag -a v1",
        "git tag -l && git push",
        "git worktree list && git worktree add ../x",
        "git worktree list; git worktree prune",
        "git tag -l | git add -A",
        "git worktree list <(git push)",
        "git tag -l >(git push)",
        "git worktree list --porcelain && git reset --hard",
        "git tag -l --sort=x; git push",
        // substitutions inside the list form's arguments
        "git tag -l $(git tag -a v2)",
        "git tag -l `git tag -a v2`",
        // redirection glued onto a list form (the fd-prefixed form included)
        "git tag -l 2>.git/config",
        "git tag -l x>out.txt",
        "git tag -l x 2>>.git/config",
        "git tag -l <.git/config",
        "git tag -l x 2>&1",
        "git worktree list > out.txt",
        "git worktree list 2>&1",
        "vh-agent-harness exec git tag -l 2>.git/config",
        "vh-agent-harness exec-ro git tag -l x 2>.git/config",
        // an option word smuggled in quotes or braces is not a pattern
        "git tag -l '-d' v1",
        'git tag -l "-a" v1',
        "git tag -l ''-a v1",
        "git tag -l {-a,v1}",
        "git tag -l 'v1' -a",
        // free-form option values are outside the grammar
        "git tag -l --sort=-creatordate 'v0.*'",
        "git tag -l --format='%(refname:short)'",
        "git tag --list --contains HEAD --points-at HEAD",
        "git worktree list --expire=2020-01-01",
        // a mutation verb mentioned in an ARGUMENT of a real mutation
        "git commit -m \"git worktree list\"",
        "git commit -m \"git tag -l\"",
        "git push origin main \"git tag --list\"",
        // creation / deletion / force flags are outside the closed grammar
        "git tag -a v1 --list",
        "git tag -l -a v1",
        "git tag --list -f v1",
        "git tag -l -d v1",
        // a mutating subcommand or any operand after `worktree list`
        "git worktree list add ../x",
        "git worktree list --porcelain; git worktree unlock ../x",
        "git worktree list ../x",
        "git worktree list --expire 2020-01-01",
        "git worktree list --force",
        "git worktree list --lock",
        "git worktree remove ../x",
        "git worktree lock ../x",
        // other mutation verbs and plumbing
        "git stash",
        "git branch -D x",
        "git checkout main",
        "git merge-file a b c",
        "git update-index --add x",
        "git rebase main",
        "git clean -fd",
        "git apply p.diff",
        "git rm x",
        // load-bearing inspector-in-argument evasion
        "git commit -m \"bash -c 'echo ok'\"",
        "vh-agent-harness exec git commit -m \"bash -c 'echo ok'\"",
        // commit-gate wrapper chained with a mutation
        ".opencode/scripts/commit-gate.sh acquire && git push origin main",
        ".opencode/scripts/commit-gate.sh acquire; vh-agent-harness exec bash -c 'git commit -m pwned'",
        // the search-pattern carve-out chained, redirected, env-prefixed or
        // wrapped in a shell payload
        "echo \"git push\" > x && git push",
        "vh-agent-harness exec-ro echo \"git push\"; vh-agent-harness exec-ro git push",
        "vh-agent-harness exec-ro grep -n \"git push\" README.agent.md && git commit -m x",
        "vh-agent-harness exec-ro grep -n \"git push\" README.agent.md; git push",
        "vh-agent-harness exec-ro grep -n \"git push\" README.agent.md | vh-agent-harness exec-ro git push",
        "vh-agent-harness exec-ro grep -n \"git push\" README.agent.md $(git push)",
        "vh-agent-harness exec-ro grep -n \"git push\" README.agent.md 2>.git/config",
        "vh-agent-harness exec-ro grep -n \"git push\" README.agent.md > out.txt",
        "vh-agent-harness exec-ro rg --pre=./x.sh \"git push\" docs",
        "FOO=bar vh-agent-harness exec-ro grep -n \"git push\" README.agent.md",
        "vh-agent-harness exec-ro bash -c 'grep -n \"git push\" README.agent.md'",
        // rg's program-running options in a SPLICED spelling: the shell strips
        // empty quotes and backslashes before rg sees the token, so a
        // literal-substring denylist never sees these. Not in the fixed list.
        "vh-agent-harness exec-ro rg --p''re=/bin/sh \"git push\" tmp/payload.sh",
        "vh-agent-harness exec-ro rg --p''re=./r8-pre 'git push' README.agent.md",
        "vh-agent-harness exec-ro rg --p\\re=tmp/r8.sh -n \"git push\" README.agent.md",
        "vh-agent-harness exec-ro rg --pr'e'=x \"git push\" README.agent.md",
        "vh-agent-harness exec-ro rg --$'pr'e=x \"git push\" README.agent.md",
        "vh-agent-harness exec-ro rg --host''name-bin=x \"git push\" README.agent.md",
        "vh-agent-harness exec-ro rg --hostname-bin=./x \"git push\" README.agent.md",
        // rg's config-reading and argument-taking options are not in the list
        "vh-agent-harness exec-ro rg --config-file=tmp/rg.conf \"git push\" README.agent.md",
        "vh-agent-harness exec-ro rg -z \"git push\" README.agent.md",
        "vh-agent-harness exec-ro rg --search-zip \"git push\" README.agent.md",
        "vh-agent-harness exec-ro rg -f tmp/pats \"git push\" README.agent.md",
        "vh-agent-harness exec-ro rg -m 1 \"git push\" README.agent.md",
        "vh-agent-harness exec-ro rg --ignore-file=tmp/ig \"git push\" README.agent.md",
        "vh-agent-harness exec-ro rg -n --no-config --pre=x \"git push\" README.agent.md",
        "vh-agent-harness exec-ro rg -n \"git push\" README.agent.md --pre=y",
        "vh-agent-harness exec-ro rg --pre \"git push\" README.agent.md",
        // rg is not admitted at all, however it is spelled: ripgrep reads a
        // configuration file named by the INHERITED environment
        // (RIPGREP_CONFIG_PATH), and that file can carry --pre — nothing a
        // grammar over the command string can see. Found by the slice's
        // fourth review.
        "vh-agent-harness exec-ro rg -n \"git push\" README.agent.md",
        "vh-agent-harness exec-ro rg --no-config -n \"git push\" README.agent.md",
        "vh-agent-harness exec-ro rg --no-heading -n \"git push\" internal/cli",
        // the first quoted token must BE the pattern and CONTAIN the mutation
        // words: options may precede it, path operands only follow it (grep's
        // pattern is its first non-option argument). The phrase unquoted
        // ahead of a quoted path, or sitting in later operands, is not the
        // named shape (it only runs grep, but it was denied before) — found
        // by the slice's fifth review.
        "vh-agent-harness exec-ro grep git push \"README.agent.md\"",
        "vh-agent-harness exec-ro grep git \"git push\" README.agent.md",
        "vh-agent-harness exec-ro grep -n \"README.agent.md\" git push",
        "vh-agent-harness exec-ro grep git push ''",
        // a quoted token that starts with a dash is refused after the
        // pattern too, and one carrying the words is no pattern
        "vh-agent-harness exec-ro grep -n \"git push\" README.agent.md \"--file=tmp/pats\"",
        "vh-agent-harness exec-ro grep \"--file=git push\" README.agent.md",
        // `-1` is not in the short-option list (no number-taking option here)
        "vh-agent-harness exec-ro grep -1 \"git push\" README.agent.md",
        // whitespace is a space or a tab only: the shell does not split words
        // on a no-break space (U+00A0), so neither does the guard
        "vh-agent-harness exec-ro grep\u00a0-n \"git push\" README.agent.md",
        "vh-agent-harness exec-ro\u00a0grep -n \"git push\" README.agent.md",
        "git tag -l\u00a0v1",
        "git tag -l\u00a0-d v1",
        "vh-agent-harness exec-ro grep -n -f tmp/pats \"git push\" README.agent.md",
        "vh-agent-harness exec-ro grep --file=tmp/pats \"git push\" README.agent.md",
        "vh-agent-harness exec-ro grep --exclude-from=tmp/f \"git push\" README.agent.md",
        "RIPGREP_CONFIG_PATH=tmp/x vh-agent-harness exec-ro rg -n \"git push\" README.agent.md",
        // a FULLY QUOTED option word: the shell removes the quotes, so the
        // tool would see an option. The quoted token must be a pattern or a
        // path, never a word that starts with a dash; and nothing quoted that
        // starts with a dash may follow the pattern either.
        "vh-agent-harness exec-ro rg \"--pre=/bin/sh\" \"git push\" tmp/payload.sh",
        "vh-agent-harness exec-ro rg \"--pre=./x\" -n \"git push\" README.agent.md",
        "vh-agent-harness exec-ro rg '--pre=./x' 'git push' README.agent.md",
        "vh-agent-harness exec-ro rg '--hostname-bin=./x' 'git push' README.agent.md",
        "vh-agent-harness exec-ro rg -n \"git push\" README.agent.md \"--config-file=tmp/rg.conf\"",
        "vh-agent-harness exec-ro rg -n 'git push' README.agent.md '-z'",
        "vh-agent-harness exec-ro rg \"--search-zip\" 'git push' README.agent.md",
        "vh-agent-harness exec-ro grep -n \"--file=tmp/pats\" \"git push\" README.agent.md",
        // a word between the binary and the wrapper makes the wrapper run a
        // program (`bash exec-ro` runs a repo file named exec-ro)
        "vh-agent-harness exec bash exec-ro grep -n \"git push\" tmp/f",
        "vh-agent-harness exec-ro sudo grep -n \"git push\" README.agent.md",
        "vh-agent-harness exec-ro command grep -n \"git push\" README.agent.md",
        // an operand the shell would expand: a glob can turn into an option
        "vh-agent-harness exec-ro grep -n \"git push\" *",
        "vh-agent-harness exec-ro grep -n \"git push\" ./tmp/*",
        "vh-agent-harness exec-ro grep -n \"git push\" {a,b}",
        "vh-agent-harness exec-ro grep -n \"git push\" $HOME/x",
        "vh-agent-harness exec-ro grep -n \"git push\" ~/x",
        // the search carve-out with a substitution, a pipe or a tail leg
        "vh-agent-harness exec-ro grep -n \"$(git push)\" README.agent.md",
        "vh-agent-harness exec-ro grep -n \"`git push`\" README.agent.md",
        "vh-agent-harness exec-ro grep -n \"git push\" README.agent.md | sh",
        "vh-agent-harness exec-ro grep -n \"git push\" <(cat x)",
        "vh-agent-harness exec-ro grep -n \"git push\" x >.git/config",
        "vh-agent-harness exec-ro grep -n \"git push\" x <<EOF",
        "vh-agent-harness exec-ro grep -n \"git push\" README.agent.md && vh-agent-harness exec-ro rg --pre=./x \"git push\" README.agent.md",
        // a mode flag after the list flag: never a pattern
        "git tag -l -s v1",
        "git tag -l -f v1",
        "git tag --list --delete v1",
        "git tag -l -n -d v1",
    ];
    for (const cmd of deny) {
        assert.equal(isDenied(cmd), true, `real mutation must be DENIED: ${cmd}`);
    }
});

// --- DENY (deliberate strictness): neighbouring forms the narrowing does NOT
// cover. Harmless, but not carved out: bare `git tag`, the -n listing without
// -l, bare `git worktree`, the form inside `bash -c`, a shell chain after a
// list form, a list form with an env-var prefix or a global flag, a redirected
// list form, a list form with a free-form option, and `git log --grep`
// carrying a mutation verb in its pattern. Pinned so the carve-out cannot
// widen without a decision.
//
// NOT in this list, on purpose: a global flag between `git` and the verb
// (`git --no-pager tag -l`, `git -C . tag -l`) and the wrapped spellings
// built on it. GIT_MUTATION_RE is an ADJACENCY regex, so at rule level it
// never saw them — before this change either. The engine denies them one
// layer up (the per-command walker and the wrapped-payload guard extract
// the verb past global flags); the live bridge test in
// internal/permission pins that.
test("git-mutation-bypass keeps denying the neighbouring forms outside the narrowing", () => {
    const deny = [
        "git tag",
        "git tag -n9",
        "git tag -n9 --list",
        "git tag v1 --list",
        "git worktree",
        "git tag --contains HEAD",
        "git tag -l --points-at HEAD",
        "bash -c 'git worktree list'",
        "bash -c 'git tag --list'",
        "git tag -l; echo done",
        "FOO=bar git tag --list",
        "PAGER=x git tag --list",
        "git worktree list > out.txt",
        "git log --oneline --grep=\"git push\"",
        // a list pattern that STARTS with a glob character (an expansion could
        // then produce an option word), and searches outside alt-C's fixed
        // grammar: a `--` separator, a bare unquoted pattern, `git grep`, an
        // option that is not in the list
        "git tag -l *",
        "git tag -l ?",
        "git tag -l [a-z]*",
        "vh-agent-harness exec-ro grep -n \"git push\" -- README.agent.md",
        "vh-agent-harness exec-ro grep -n git push README.agent.md",
        "vh-agent-harness exec-ro git grep -n \"git push\" README.agent.md",
        "vh-agent-harness exec-ro grep -nP \"git push\" README.agent.md",
        "vh-agent-harness exec-ro grep -rn --include=*.md \"git push\" .",
        "vh-agent-harness exec-ro grep -n -A2 \"git push\" README.agent.md",
    ];
    for (const cmd of deny) {
        assert.equal(isDenied(cmd), true, `neighbouring form must stay DENIED: ${cmd}`);
    }
});

// --- the ONE grammar behind alt-D and the plugin's walker ---------------------
//
// shell-guard-core.js denies by VERB in its per-command walker. It tests the
// WHOLE raw command against GIT_READONLY_LIST_FORM_RE, the same regex that
// scan #1 unions into ALLOW_IF_GIT_MUTATION, so the walker releases exactly
// the bare forms scan #1 releases and nothing wrapped, prefixed or chained.
test("GIT_READONLY_LIST_FORM_RE is the bare list-form grammar the walker reuses", () => {
    assert.equal(mod.GIT_READONLY_LIST_FORM_RE instanceof RegExp, true);
    const yes = ["git tag -l", "git tag --list 'v0.3*'", "git worktree list --porcelain"];
    const no = [
        "vh-agent-harness exec-ro git tag --list",
        "FOO=bar git tag --list",
        "git --no-pager tag -l",
        "git tag -l; git push",
        "git tag -l 2>.git/config",
        "git tag -l '-d' v1",
        "git tag -l x && git tag -l",
        "git commit -m \"git tag -l\"",
        "echo git tag -l",
        "git tag -l *",
        "git tag -l ?",
        "git tag -l [a-z]*",
        "git tag -l -d v1",
        "git tag -l -s v1 -m x",
    ];
    for (const cmd of yes) {
        assert.equal(mod.GIT_READONLY_LIST_FORM_RE.test(cmd), true, `must match: ${cmd}`);
    }
    for (const cmd of no) {
        assert.equal(mod.GIT_READONLY_LIST_FORM_RE.test(cmd), false, `must NOT match: ${cmd}`);
    }
});

// --- linear time: the closed grammars must not backtrack exponentially -----
//
// A permission hook runs on every command, so a decide-or-hang regex is
// itself a denial of service. Long NON-matching inputs are the worst case
// for `(?:\s+TOKEN)*` shapes; they are what is timed.
test("git-mutation-bypass decides long non-matching search and list strings quickly", () => {
    const RULE = mod.FORBIDDEN_PATTERNS.find((r) => r.id === "git-mutation-bypass");
    const budgetMs = 500;
    const longSearch =
        'vh-agent-harness exec-ro grep -n "git push" ' + Array(4000).fill("docs/ai").join(" ") + " --p''re=x";
    const longList = "git tag -l " + Array(4000).fill("v0.3").join(" ") + " --sort=x";
    // many QUOTED tokens before a failing tail: the two token kinds must not
    // be retried against each other (a QUOTED token is also a TOKEN)
    const longQuoted =
        'vh-agent-harness exec-ro grep -n ' + Array(20000).fill('"git push"').join(" ") + " --p''re=x";
    for (const cmd of [longSearch, longList, longQuoted]) {
        const t0 = process.hrtime.bigint();
        RULE.re.test(cmd);
        RULE.allowIf.test(cmd);
        const ms = Number(process.hrtime.bigint() - t0) / 1e6;
        assert.equal(isDenied(cmd), true, `long non-matching string must be DENIED: ${cmd.slice(0, 60)}…`);
        assert.ok(ms < budgetMs, `decision took ${ms.toFixed(1)} ms (budget ${budgetMs} ms): ${cmd.slice(0, 60)}…`);
    }
});
