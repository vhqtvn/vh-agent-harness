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
| `vh-agent-harness exec` | Inside the project runtime backend (host under `host-shell`; inside the container under `proxy`/`docker-compose`) | Non-git mutation allowed. Blocked: a git mutation in the payload (a Go backstop in the binary denies it before the binary's own permission gate runs), the forbidden patterns, and reaching the commit gate through the wrapper. The binary evaluates the command as `vh-agent-harness exec …`; an `ask` from the engine is treated as a deny there, because no operator prompt is attached |
| `vh-agent-harness exec-ro` | Read-only intent, classified host-side BEFORE backend dispatch | Prompt-free allowlisted classifier; default-deny of anything not proven read-only. A DENY is final for exec-ro: it never rewrites or re-runs the command. Its notice then names the next rung for the same work — `exec-sandbox` where the calling role holds that grant, or the bare command, which goes through the normal permission table. What is forbidden is evading a shell-guard plugin deny (`Blocked by shell-guard rule …`) by running the same operation through another verb, or re-issuing the same command through another verb merely to dodge the verdict |
| `vh-agent-harness exec-sandbox` | Host-local kernel sandbox (Landlock + seccomp) for read-code that fits its profile | No shell-guard gate runs inside it; while the sandbox is active the boundary is the kernel. Default profile: writes only under `./tmp/` (and `/dev/null`); every other path is read-only or inaccessible — reads are limited to the repo root and the system paths (`/usr`, `/bin`, `/sbin`, `/lib*`, `/etc`, `/dev`). Network syscalls are denied under the default `--net=deny` policy (local socket pairs included). A toolchain installed under the home directory cannot start there. Host-local only — does not follow a command into `proxy`/`docker-compose` backends |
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
