# Shell execution — the exec-family golden rule and forbidden patterns

> This is the agent-side shell contract for this repo: how to run commands,
> which verbs exist, and the high-risk patterns the `shell-guard` plugin denies.
> The authoritative per-repo permission surface is this repo's own
> `opencode.jsonc` grants plus `.opencode/plugins/shell-guard.js` (which loads
> the rule engine and the deny list). This doc explains the shared contract
> those surfaces enforce.

## The golden rule

Run project commands through the `vh-agent-harness` exec-family verbs — never
host-level `python`, `pytest`, `npm`, `pnpm`, `yarn`, or `docker compose`
directly. Host-level invocations fall outside the permission model's parsed,
sanctioned path: they burn operator confirmation prompts, run against the wrong
environment (host instead of the project runtime), and cannot be classified for
safety.

Pick the narrowest verb that fits the work:

| Verb | What runs where | Safety boundary |
|------|-----------------|-----------------|
| `vh-agent-harness exec` | Inside the project runtime backend (host under `host-shell`; inside the container under `proxy`/`docker-compose`) | Non-git mutation allowed. Blocked: a git mutation in the payload (a Go backstop in the binary denies it before the binary's own permission gate runs), a direct `rg` payload carrying `--pre` or `--hostname-bin` (see "Flag rules for read tools"), the forbidden patterns, and reaching the commit gate through the wrapper. The binary evaluates the command as `vh-agent-harness exec …`; an `ask` from the engine is treated as a deny there, because no operator prompt is attached |
| `vh-agent-harness exec-ro` | Read-only intent, classified host-side BEFORE backend dispatch | Prompt-free allowlisted classifier; default-deny of anything not proven read-only. It classifies the REAL arguments of the command, never a string re-split on whitespace (see "Flag rules for read tools"). A DENY is final for exec-ro: it never rewrites or re-runs the command. Its notice then names the next rung for the same work — `exec-sandbox` where the calling role holds that grant, or the bare command, which goes through the normal permission table. What is forbidden is evading a shell-guard plugin deny (`Blocked by shell-guard rule …`) by running the same operation through another verb, or re-issuing the same command through another verb merely to dodge the verdict |
| `vh-agent-harness exec-sandbox` | Host-local kernel sandbox (Landlock + seccomp) for read-code that fits its profile | No shell-guard gate runs inside it; while the sandbox is active the boundary is the kernel. Default profile: writes only under `./tmp/` (and `/dev/null`); every other path is read-only or inaccessible — reads are limited to the repo root and the system paths (`/usr`, `/bin`, `/sbin`, `/lib*`, `/etc`, `/dev`). Network syscalls are denied under the default `--net=deny` policy (local socket pairs included). A toolchain installed under the home directory cannot start there. Host-local only — does not follow a command into `proxy`/`docker-compose` backends. When the kernel primitives are unavailable and the mode is `best-effort` (mode `off` runs directly, with no warning and no classifier), it prints a loud warning and falls back to the `exec-ro` classifier's argv form on the REAL arguments — the same flag rules, but without the shell-metacharacter gate and without kernel isolation |
| `vh-agent-harness shell` | Interactive shell in the runtime | Not for agents — use only when a human explicitly asks for interactive use |

Command hygiene that keeps you on the sanctioned path:

- **Files via the Write tool, never shell heredocs or redirection** (`cat <<EOF`,
  `cat > file`, `printf > file`). This is a structural deny, not a style rule:
  heredoc-in-braces plus redirection cannot be safely parsed and is refused.
- **Env vars and `timeout` go INSIDE `exec bash -c '...'`**, never as a host
  prefix before the verb — a host prefix runs on the host and never reaches the
  container.
- **Scratch files under the repo's `./tmp/`** (see the `system-tmp-access` rule
  below), written with the Write tool.
- **Simple single commands over `&&`-chains.** A chain parses as N commands and
  each must independently match an allowlist entry; scripts you write to
  `./tmp/` and run as one invocation are the sanctioned form for multi-step work.

## Forbidden patterns

The `shell-guard` plugin refuses this high-risk list BEFORE any allowlist grant
is consulted — a configured `allow` cannot rescue a denied command. If a deny
fires, do NOT paraphrase or split the command to evade it: read the rule's
`why`, pick the canonical alternative, or surface the situation to the
operator. The rules live in `.opencode/repo-configs/forbidden-patterns.core.js`
(generic core) plus `.opencode/repo-configs/forbidden-patterns.project.js`
(project overlay); each carries the remedy the rule itself prescribes.

Core rules (every adopter):

| Pattern | Denied form | Canonical alternative |
|---------|-------------|----------------------|
| `apt-install-ad-hoc` | `apt-get install …` at runtime | Packages belong in the Dockerfile — add the dep and rebuild the image; runtime installs vanish on the next rebuild and create silent drift |
| `user-group-mutation` | `usermod` / `groupmod` / `groupadd` / `useradd` / `gpasswd` / `chpasswd` | Fix the image / compose file, not the running container |
| `ssh-host-key-bypass` | `ssh -o StrictHostKeyChecking=no` / `-o UserKnownHostsFile=/dev/null` | Run `vh-agent-harness ssh-trust <host>` once on the host (the remedy the rule itself prescribes; the verb is pending CLI implementation), then ssh from inside with no flags |
| `scp-upload` | `scp … user@host:` deploys | Land changes via the configured release flow (git push + on-host pull, or container image rebuild) — scp leaves the host out of sync with git |
| `system-tmp-access` | any read/write of system `/tmp` | Use the repo `tmp/` (relative) for scratch, or `/workspace/tmp/` inside the dev container — out-of-repo writes trigger permission prompts and break unattended runs |
| `git-mutation-bypass` | raw `git add` / `commit` / `reset` / `push` / … | Git mutations route through the committer agent and `.opencode/scripts/commit-gate.sh` only (see `.opencode/docs/git-execution-routing.md`). Where `core/gated-commit` is not selected there is no committer route: preserve the work, report the missing route, and request separately-authorized activation or operator handling — the raw-git denial is unconditional on every profile |

Project-overlay classes. None of these is an active rule in the core engine,
and the harness does not ship a ready-made rule for every one of them: the example scaffold
(`vh-agent-harness example .opencode/repo-configs/forbidden-patterns.project.js`)
carries templates for three of the points below — a secret on the command line,
a mutation of a Terraform-managed cloud resource, and an enumeration of auth
tables through `psql` — while a Docker-socket rule or a raw-database-write
rule a project writes itself. A project is protected by any of them only after
it adds the rules to its own `forbidden-patterns.project.js` (a fresh install
seeds that file blank, so until then only the six core rules above are denied;
check your repo's own file for the live list):

- **Docker socket access** — mounting `/var/run/docker.sock` into the dev
  container, or `chmod`/`groupmod`/`usermod` on the socket or its group.
- **Cloud-provider lifecycle on Terraform-managed resources** — provider CLI
  mutating verbs (`<provider> <service> create/delete/update`); if Terraform
  lacks permissions, stop and ask the operator.
- **Raw database writes against protected/auth tables** and identity-table
  enumerations.
- **Project JWT secrets / token-forging material on the command line** —
  authenticate through the project's documented login flow with credentials
  sourced from env files, never inlined.

Agent charters (e.g. the build agent prompt) additionally forbid reading or
writing cloud-provider credential files (`~/.<provider>/credentials`, kube
configs) — cloud credentials must never reach the VPS. That is charter-level
discipline, not a core mechanical deny; a project wanting mechanical denial
adds a rule to `forbidden-patterns.project.js`.

**Inspector carve-outs and their limit.** Read-only inspector carve-outs exempt
benign references to a trigger (`grep`/`echo`/`which`/`ls` of the literal). A
carve-out that puts an inspector in command position carries a whole-string
chain-guard: it is refused whenever ANY shell control or substitution operator
appears anywhere in the command (`&&`, `||`, `;`, a newline, `&`, `|`, a
backtick, `$(…)`, process substitution) — so `echo X && dangerous Y`,
`echo X; dangerous Y` and `cat f | dangerous Y` are all DENIED, not exempted.
One limit of that guard: the generic builder behind the infra rules (`apt`,
user/group mutation, ssh host-key bypass, scp) also exempts an inspector right
inside a `bash -c '…'` quote, and that alternative is not anchored to the
start of the command, so an operator BEFORE that position is not seen —
`usermod -aG docker u; bash -c 'ls usermod'` is exempted at that scan. The
bare form is still DENIED by the per-command read-only allow list the engine
applies next. The git carve-out has no such limit: both of its alternatives are
anchored. The scan stays naming-level, not adversarial-proof: it
matches the trigger's name on the raw command string and does not model shell
structure, so a payload that never spells the name is left to the engine's
other checks and to the permission table. If a benign form is denied, surface
it to the operator instead of restructuring the command to evade the deny.

## Flag rules for read tools

A read-only tool can carry a flag that runs a program or writes a file. The
`shell-guard` plugin has no structural flag rule for a bare command — its scan
is naming-level on the raw command string — so these flags are denied where
the binary holds the REAL arguments. Two places run the classifier: `exec-ro`,
and the classifier's argv form that the `exec-sandbox` best-effort fallback
runs. The classifier's older write-flag rules (`sort -o`, `sed -i`,
`find -delete`, the git write flags) run in those two places and nowhere else.
The rule added here covers rg's two program-executing flags; it runs in the
same two places and at the `exec` gate, which reads a direct `rg` payload and
applies no other flag rule.

**`rg`: `--pre` runs a pre-processor over every searched file, and
`--hostname-bin` runs a program to determine the system's hostname.**

- `vh-agent-harness exec-ro rg …` denies either flag in its attached and in
  its separated form (`--pre=./x.sh`, `--pre ./x.sh`), wherever it stands. A
  `--` that ripgrep consumes as the VALUE of the option before it
  (`rg -e -- --pre=./x.sh .`) is no options terminator, so a flag after it is
  still denied. After a real `--` the spelling is an operand: `rg -- --pre=x f`
  searches for the literal and is allowed.
- `vh-agent-harness exec rg …` denies a direct `rg` payload carrying either
  flag, in the same forms. That gate does not default-deny: `find -delete`,
  `sort -o`, `sed -i` and git write flags through `exec` are what `exec`
  exists to run.
- Every denial names the flag, what it runs, and the remedy — "To search for a
  flag literal that carries no whitespace, write the pattern after `--`." A
  flag-shaped literal that carries whitespace stays subject to the option-text
  rule below, even after a `--`.

**KNOWN LIMIT — a bare `rg --pre=…` is not denied.** The plugin returns `allow`
for a bare `rg --pre=./x.sh pat .`, and the permission table lists `rg *` as
allow, so nothing prompts for it. The remedy is `vh-agent-harness exec-ro rg …`
(or `vh-agent-harness exec rg …`), which denies the flag. A raw-string rule in
the plugin cannot close this: a command substitution can assemble the flag at
run time, so such a rule never converges.

Further known limits of the two gates:

- **The `exec` gate reads a DIRECT `rg` payload only** — the payload's first
  word must be `rg`. A launcher or a path-spelled binary in front of it
  (`vh-agent-harness exec env rg --pre=x .`,
  `vh-agent-harness exec ./rg --pre=x .`) and a shell payload
  (`vh-agent-harness exec bash -c 'rg --pre=x .'`) are not scanned. `exec-ro`
  denies the first two by default (the leading binary is not in the read-only
  set); for a shell payload, call `exec-ro rg …` directly.
- **A value position is not skipped, deliberately.** `rg -e --pre=x pat` is
  denied although ripgrep would read `--pre=x` as the pattern. Skipping a
  value position would make the deny depend on ripgrep's option table, and an
  option the table does not know is read as value-taking. Write the pattern
  after `--` instead.
- **Not closed by either gate.** A configuration file named by the inherited
  `RIPGREP_CONFIG_PATH` environment variable can carry `--pre`, and `-z` /
  `--search-zip` runs decompression binaries found on `PATH`.

**The quoted-operand loosening (reviewed).** `exec-ro` classifies the real
arguments, so under `exec-ro` a flag-shaped fragment INSIDE ONE quoted
operand is treated as data — the receiving program cannot read it as an
option:

| Command | Verdict | Why |
|---------|---------|-----|
| `vh-agent-harness exec-ro git log --grep "a --output=b"` | ALLOWED | `a --output=b` is one argument: the pattern |
| `vh-agent-harness exec-ro git diff --output=tmp/out.txt` | STILL DENIED | the flag is its own argument |
| `vh-agent-harness exec-ro git log --grep=x --output=f` | DENIED | the flag is its own argument |

Whitespace inside ONE argument is data in three shapes, and in all three the
program reads the argument whole:

- an OPERAND — `git log --grep "a --output=b"` is a search;
- the VALUE an option takes as the next argument — `git -C "<repo>/a commit"
  log` runs `log` in the directory `a commit` inside the repo (the path is
  still classified against the repo: an absolute path inside it is accepted, a
  relative or outside path is denied; and the config/exec git globals still
  deny);
- the VALUE a long option carries after `=` — `git log --format="%H %s"`
  arrives as the one argument `--format=%H %s`.

Only the whitespace inside the argument is ignored. The value an option takes
as the next argument is still read: a flag-shaped word there is denied, like
`rg -e --pre=x pat` under the rg rule above.

A flag that is its own argument is denied exactly as before, and the
shell-metacharacter gate is unchanged.

The loosening rests on one premise: the runtime backend hands the program the
SAME arguments the classifier read. The `host-shell`, `bare` and
`docker-compose` backends forward the arguments unchanged. The `proxy` backend
appends the payload to the project's wrapper command, so that wrapper must
forward its arguments unchanged (`"$@"`); a wrapper that re-joins them (`$*`,
`eval`) splits an operand again, and its fragment reaches the program as an
option of its own.

**Option text that carries whitespace is denied.** The loosening above is for
the three data shapes only. An argument that BEGINS WITH `-` and carries
whitespace — a space, a tab, a carriage return, or any other character the
string form split on — is option text, and a tool reads it as options: GNU
sort reads the single argument `"-ro --output"` as `-r`, then `-o` with the
file name ` --output`, and it reads the same with a carriage return in place
of the space. The flag rules compare whole arguments, so `exec-ro` (and the
`exec-sandbox` fallback) denies such an argument instead of guessing how each
tool reads it:

| Command | Verdict | Why |
|---------|---------|-----|
| `vh-agent-harness exec-ro sort "-ro --output"` | DENIED | option text in one argument |
| `vh-agent-harness exec-ro sort "-k 2" f` | DENIED | the same |
| `vh-agent-harness exec-ro git log "--grep a --output=b"` | DENIED | the option and its value in one argument |
| `vh-agent-harness exec-ro git log --format="%H %s"` | ALLOWED | the whitespace is inside the VALUE a long option carries after `=` |
| `vh-agent-harness exec-ro git log --since="2 days ago"` | ALLOWED | the same shape |
| `vh-agent-harness exec-ro git -C "<repo>/a commit" log` | ALLOWED | the whitespace is inside the VALUE an option takes as the next argument (an in-repo path) |
| `vh-agent-harness exec-ro sort "--o=out file" in` | DENIED | `--o` abbreviates the denied `--output` |

The value a long option carries after `=` is data, unless the option's name
abbreviates a denied flag OR a git global flag the classifier reads
(`--git-dir`, `--work-tree`, `--namespace`, …): GNU sort and `git grep`
accept an unambiguous abbreviation of a long option (`--o=` is `--output=`),
and the classifier denies the spelling for every tool alike rather than model
which tool abbreviates. Pass options and their values as separate arguments,
or attach a long option's value with `=`.

**Residuals — forms the flag rules do not match.** `exec-ro` is a heuristic
denylist; `exec-sandbox`, not this list, is the authoritative layer. The
forms known today follow. The cluster and bare-flag forms are given as
SEPARATE arguments; spelled as ONE argument that begins with `-` and carries
whitespace, they are option text and the option-text guard above denies them.
The two `--name=value` forms whose names abbreviate no denied flag
(`--compress-program=`, `--temporary-directory=`) are not matched in either
spelling: the value after `=` is data even with whitespace in it
(`sort "--compress-program=./p x" in` is allowed). The abbreviations
(`--o=out`, `--open=x`) are residuals only while they carry no whitespace:
with whitespace in the one argument the option-text guard denies them
(`sort "--o=out file" in`).

- `sort -ro out in`, `sort -nro out in` — a combined short cluster with
  another letter ahead of the `o`. `-o` takes its value attached or next, so
  every `-o…` argument is denied (`sort -oout in`, `sort -o out in`); the
  rule does not read inside a cluster.
- `sort --o=out in` — an abbreviation of `--output` that carries no
  whitespace.
- `sort --compress-program=PROG in` (runs PROG over the temporary files) and
  `sort -T DIR in` / `--temporary-directory=DIR` (writes temporary files
  under DIR).
- `sed -n --sandbox -ni p f` — a short cluster that contains `i`. `-i` and
  `--in-place` are denied as whole arguments; a cluster is not read.
- An abbreviation of a denied long flag that carries no whitespace, in any
  tool that accepts abbreviations — the rule compares whole names. Known
  tools: `sort --o=out in` (above) and `git grep --open=x pat` (`git grep`
  accepts unambiguous abbreviations of its long options, so `--open` is
  `--open-files-in-pager`, which runs a pager). `git diff` and `git log`
  match their own option names exactly — git rejects `git diff --numsta` and
  `git log --onelin` — so an abbreviated `--ext-diff` or `--textconv` never
  runs there.

## Repo-relative paths, never absolute home-dir paths

Always reference files repo-relative (`docs/...`, `tmp/...`, `.opencode/...`)
or resolve them from the project root. Enforcement rationale: hardcoded
absolute `/home/<user>/...` paths are the recurring cause of
`external_directory` permission prompts — a fat-fingered username produces an
out-of-project path, and the path-based matcher trips on it every time. A
repo-relative reference keeps the command inside the project, so the matcher has
no out-of-project directory to prompt about. What the `shell-guard` plugin does
with paths: for the `read` tool it resolves a repo-relative path against the
repo root and refuses a path that does not exist without raising a prompt. For
a bash command it never resolves or rewrites repo-relative path operands
against the repo root. Path-sensitive checks that do apply to bash command
strings are the `system-tmp-access` rule (a regex on the raw command), the git
`-C` / `--git-dir` classification (a relative `-C` is denied), and the path
regexes of any project rule.

## Cross-references

- `.opencode/plugins/shell-guard.js` — the enforcement plugin (entry) and
  `shell-guard-core.js` (decision engine).
- `.opencode/repo-configs/forbidden-patterns.core.js` — the generic deny-rule
  source this doc summarizes (inspect it for the live regexes and carve-outs).
- `.opencode/docs/git-execution-routing.md` — the git-mutation routing rule and
  the committer agent's commit-gate protocol.
- `AGENTS.md` → "Shell, container, and workspace hygiene" — the operating-model
  summary that points here.
