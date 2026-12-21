# compaction-primitives.project.md (project compaction-recovery block)

This note documents a project-specific block that the generic
`compaction-primitives.js` deliberately OMITS, so a consuming project can
re-add it via its own overlay / local config.

## What was removed

The source harness's `compaction-primitives.js` carried a **demo-API-credentials
compaction block** that, during compaction, would preserve a set of
`<BRAND>_DEMO_*` environment-variable references (account, password, API base,
JWT secret) and the `.env.local` sourcing pattern used to drive the demo VPS API
end-to-end. Those literals are project-specific (demo infra, project JWT secret
name, project env-var prefix), so the generic template removes them.

## How to re-add it in your project

If your project drives a demo/integration API the same way, carry the block in
your own overlay plugin, or in `docs/ai/codebase-operational-primitives.md`
(which the core block points to). The core `compaction-primitives.js` loads no
project file — it injects one fixed block — so a block written into the managed
plugin would only become a frozen consumer edit. Preserve:

- `{{PROJECT_SLUG}}_DEMO_ACCOUNT`
- `{{PROJECT_SLUG}}_DEMO_PASSWORD`
- `{{PROJECT_SLUG}}_DEMO_API_BASE`
- `{{PROJECT_SLUG}}_JWT_SECRET` (never echo or paste on a command line —
  a charter rule in this harness, mechanically denied only where the project
  adds its own shell-guard rule for it; log in via the auth endpoint to mint a
  token instead)
- the `.env.local` sourcing pattern

## Why it lives in the overlay, not the core

Compaction primitives that reference a specific project's env-var names and a
specific demo host are `overlay` ownership class: the project supplies its own
instance. The generic plugin keeps only brand-free, project-agnostic compaction
guarantees.
