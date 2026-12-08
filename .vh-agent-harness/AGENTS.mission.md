<!-- PROJECT mission — composed into AGENTS.md after AGENTS.core.md. -->

# vh-agent-harness — Mission & Project Rules

This repository builds **vh-agent-harness**: a single static Go binary that
installs, manages, and runs a repo-resident AI agent harness (OpenCode-first).
The repo **dogfoods itself** — this harness is installed here and used to
develop the harness.

## Architecture map

- `cmd/vh-agent-harness/` — entrypoint.
- `internal/` — substrate, ownership, schema, lineage, runshape, runtime, hooks,
  overlay, proposals, drift, permission, cli.
- `templates/core/` — the embedded corpus (`go:embed`). THIS is what ships into
  projects; it must stay **domain-free** (tokens only, no project specifics).
- `corpus.go` / `core_manifest.go` — embed roots + ownership classification.
- Embed-root reach (see `corpus.go`): `templates/core/` renders UNCONDITIONALLY
  into every adopter's repo via the seam; `templates/overlays/` renders
  CONDITIONALLY (only when the pack is listed under `overlays:` in
  `vh-harness-profile.yml`); `templates/{docs,examples,sys-prompts,migrations}/`
  are binary/help-surface embeds served by `vh-agent-harness docs|example|sys-prompt`
  and `help migrate` — they travel with the binary and are NEVER rendered into
  consumer repos. Conflating these tiers causes wrong file-lists when editing docs.

## Non-negotiable rules

- **Keep `templates/core/` domain-free.** No brand/domain literals; use
  `{{PROJECT_NAME}}` / `{{PROJECT_SLUG}}` / `{{COORDINATOR_DIR}}` tokens. Project
  specifics belong in overlays, never in core.
- **Future shipped surface requires an explicit default-in/default-out
  decision.** A new overlay pack or core capability ships ONLY together with a
  ledger entry in `internal/cli/bootstrap_inventory_test.go` (decision `in` or
  `out`); an `in` decision also adds the item to the frozen greenfield recipe
  `templates/install/full-harness-profile.yml` in the same change. The
  inventory coverage test fails until the decision exists. NEVER widen the
  `templates/core` minimal default to distribute new surface — reconciliation
  unions it into every existing install. Never select discovered directories
  at runtime.
- **The binary/command is `vh-agent-harness`**, never the generic `harness`. The
  concept word "harness" stays in prose; only the binary identity is full.
- **`go test ./...`, `gofmt`, `go vet`, and `make test-js` must pass** before
  commit. This is a documented obligation, not a git hook: no tool enforces
  it at commit time. `make test-js` runs the JavaScript suite; it needs Node
  22.7 or later (module-syntax detection — the `.test.js` files are ES
  modules and there is no root `package.json` type). CI runs it on 24.18.0,
  and the release wrapper's G0 runs it beside the Go checks.
- **Ownership is the safety contract.** A plain render may only overwrite
  `platform_managed` (and active `overlay_extension`); everything else is
  preserved / seeded-once / schema-reconciled. Always preview with `--dry-run`.
- **eslink checks managed-output compatibility — managed-output compatibility
  only.** The frozen-grammar ES-module link checker exists to keep the
  manager's own rendered output compatible across managed/preserved
  boundaries; never general JavaScript analysis, never semantic gate
  verification (standing honesty rider: link integrity only; behavior of
  preserved files is not verified). Charter ratified 2026-11-14
  (`researches/decisions/2026-11-14-eslink-o4-posture-charter-boundary-process-rules.md`).
- **Agent-operability is a feature.** `guide`, `--dry-run`, and the next-steps
  footers must stay accurate to the real command surface.
- **`README.agent.md` must always be up-to-date.** It is the agent operating
  manual; any change to the command surface, the configurable-file set
  (`vh-agent-harness example`), ownership, or the runtime/exec contract MUST be
  reflected there in the same change. Treat a stale `README.agent.md` as a bug.
- **In this repo only the six generic `shell-guard` rules are mechanically
  denied.** `.opencode/repo-configs/forbidden-patterns.project.js` is the empty
  scaffold, so the project-overlay classes named in the agent charters (Docker
  socket access, cloud-provider lifecycle, raw database writes, secrets on the
  command line) are charter rules here, not denies. Adding one is an
  operator decision: author it in that file (the shipped example,
  `vh-agent-harness example .opencode/repo-configs/forbidden-patterns.project.js`,
  has templates for a secret on the command line, a Terraform-managed cloud
  mutation and an auth-table read; a Docker-socket rule or a
  raw-database-write rule must be written from scratch).

## Dogfood loop

`.vh-agent-harness/` holds this repo's own profile / run-shape / AGENTS sources;
`.opencode/` is the rendered corpus. Edit `templates/core/` (the source),
rebuild, then `make update` to regenerate.

**Prefer `make update`, not a bare `vh-agent-harness update`.** `update` renders
only from the corpus embedded in the running binary, never from the working tree,
so the `Makefile` target builds first. In this dev/dogfood repo the on-disk
`templates/core/` is often newer than the PATH binary's baked-in copy; a bare
`vh-agent-harness update` will silently overwrite in-progress `.opencode/` edits
with those older bytes, and `doctor` does not detect the revert (it re-renders
from the same stale embedded corpus and byte-compares, reporting "in sync"). The
footgun is specific to a repo that edits `templates/core/`; consumers whose binary
embeds the same corpus they run with are unaffected.

This footgun is now ENFORCED, not just documented: a target that positively
looks like a source checkout (it carries BOTH `corpus.go` and `templates/core/`
at its root) is guarded. When the binary's embedded corpus DIFFERS from the
checkout's `templates/core/`:

- a LIVE `vh-agent-harness update` REFUSES (non-zero exit, before any write);
  the recovery is `make update` (the `Makefile` target rebuilds first), and
  `--allow-stale-corpus` is the explicit override;
- `vh-agent-harness update --dry-run` still previews but warns that the output
  reflects the BINARY's embedded corpus, not what a rebuilt binary would render;
- `vh-agent-harness doctor` surfaces a non-failing `dev-stale-embed` WARN and
  qualifies its `managed-drift` line ("in sync with the embedded corpus in this
  binary", never a bare "in sync"). The WARN alone never makes doctor UNHEALTHY.

A target without BOTH markers (every consumer) is completely unaffected — the
guard never fires there. The guard never asserts which side is "ahead" (a byte
comparison proves difference, not chronology); the recovery is `make update`
either way.

## Runtime

Plain Go on the host — `run-shape.yml` uses `backend: host-shell`. Build/test
with `go build` / `go test` (or `make`). No container required.

## Coordination cross-reference

Before interrupting the operator for a decision, follow the **Pre-Operator-Ask
Routing Canon** (`vh-agent-harness docs opencode-session-workflow`):
self-resolve avoidable asks (re-derive, investigate, act-if-reversible) first,
and ask the operator only for named protected decisions that survive that
triage. It is INFORMS-only and does not lower any `p0`/ownership/permission/
review/transition gate.
