package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vhqtvn/vh-agent-harness/internal/runshape"
	"github.com/vhqtvn/vh-agent-harness/internal/substrate"
)

// guide is the agent-facing orientation command. An agent (or human) pointed at
// a repo runs `vh-agent-harness guide` to learn, from the binary itself, what
// state the harness is in and exactly what to do next — install, configure,
// adopt an existing harness, or update. Every step is a concrete command or
// file edit, so an automated operator can act without external docs.
//
// --json emits the same state + steps as a machine-readable object.

// harnessState is the detected situation of the cwd's project.
type harnessState struct {
	ProjectRoot string `json:"project_root,omitempty"`
	// Phase is the top-level situation: "greenfield" (no harness), "adoptable"
	// (an existing .opencode harness not yet managed by vh-agent-harness), or
	// "installed".
	Phase          string   `json:"phase"`
	Overlays       []string `json:"overlays,omitempty"`
	RuntimeBackend string   `json:"runtime_backend,omitempty"`
	HasMission     bool     `json:"has_mission"`
}

const (
	phaseGreenfield = "greenfield"
	phaseAdoptable  = "adoptable"
	phaseInstalled  = "installed"
)

var guideJSON bool

var guideCmd = &cobra.Command{
	Use:           "guide",
	Short:         "Show what the harness needs next here (agent-facing: install/configure/update)",
	SilenceUsage:  true,
	SilenceErrors: true,
	Long: `Orient yourself (or an automated agent) in the current repo: detect the
harness state and print the exact next steps — install, configure, adopt an
existing harness, or update. Use --json for machine-readable output.

This is the recommended first command when pointing a fresh agent session at a
repo: it teaches how to operate the harness from the binary itself.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		st := detectHarnessState(cwd)
		// Warn loudly when project.config.json tokens resolve empty (W3). Emitted
		// to stderr so it is out-of-band from --json stdout and surfaces the
		// incomplete-render risk before the operator installs/updates. Non-fatal.
		warnUnresolvedProjectConfigTokens(os.Stderr, cwd)
		steps := nextSteps(st)
		if guideJSON {
			return json.NewEncoder(cmd.OutOrStdout()).Encode(struct {
				harnessState
				NextSteps []string `json:"next_steps"`
			}{st, steps})
		}
		writeGuide(cmd.OutOrStdout(), st, steps)
		return nil
	},
}

func init() {
	guideCmd.Flags().BoolVar(&guideJSON, "json", false, "emit state + next steps as JSON")
}

// detectHarnessState inspects the cwd (walking up for an install root) and
// classifies the project. An install is authoritative when a run-shape resolves
// (the seam always seeds one). Absent that, an existing .opencode tree means the
// repo is adoptable (the migrate path); otherwise it is greenfield.
func detectHarnessState(cwd string) harnessState {
	if root, rs, err := runshape.FindForRoot(cwd); err == nil && root != "" {
		st := harnessState{Phase: phaseInstalled, ProjectRoot: root}
		if rs != nil && rs.Runtime != nil {
			st.RuntimeBackend = rs.Runtime.Backend
		}
		st.Overlays = activeOverlays(root)
		st.HasMission = isRegularFile(filepath.Join(root, runshape.DirName, "AGENTS.mission.md"))
		return st
	}
	if isExistingDir(filepath.Join(cwd, ".opencode")) {
		return harnessState{Phase: phaseAdoptable, ProjectRoot: cwd}
	}
	return harnessState{Phase: phaseGreenfield, ProjectRoot: cwd}
}

// nextSteps returns the ordered, concrete actions for the detected state. Each
// entry is a self-contained instruction (command or file edit) an agent can run.
func nextSteps(st harnessState) []string {
	switch st.Phase {
	case phaseGreenfield:
		return []string{
			"Optional but recommended BEFORE install: create `.vh-agent-harness/project.config.json` " +
				"so the seeded CLAUDE.md/Makefile pick up your project values. Print the template with " +
				"`vh-agent-harness example .vh-agent-harness/project.config.json > .vh-agent-harness/project.config.json`, " +
				"then fill `mission_summary`/`architecture_summary` (and `db_user`/`db_name` if used). " +
				"Those seeds are written ONCE, so filling the config first avoids blank sections.",
			"Preview first (optional): `vh-agent-harness install --name <ProjectName> --slug <project-slug> --dry-run` " +
				"shows the per-file plan and the effective selection without writing anything.",
			"Install the harness here: `vh-agent-harness install --name <ProjectName> --slug <project-slug>` " +
				"(seeds .vh-agent-harness/ config, the .opencode/ agent corpus, and a default host-shell run-shape). " +
				"A GREENFIELD install with no selector seeds the FULL surface by default: the supervised preset, " +
				"and every shipped core capability and overlay pack that is default-in. Want the lean shape instead? " +
				"Install with `--minimal` (8-agent baseline); `--profile <preset>` seeds a specific preset. " +
				"Selectors are greenfield-only and rejected on an existing install.",
			"Then run `vh-agent-harness guide` again for configuration steps.",
		}
	case phaseAdoptable:
		return []string{
			"This repo has an existing .opencode harness but is NOT yet managed by vh-agent-harness. " +
				"Preview the adoption safely first: `vh-agent-harness install --name <ProjectName> " +
				"--slug <project-slug> --dry-run` — it lists which files would be overwritten, seeded, or " +
				"preserved WITHOUT writing anything.",
			"Adopt it: `vh-agent-harness install --name <ProjectName> --slug <project-slug>`. " +
				"Generic managed files are refreshed; your project-owned files (.gitignore, README.md, " +
				"CLAUDE.md, Makefile, plus any AGENTS.md) are preserved.",
			"Review what the install changed: `vh-agent-harness diff` and `vh-agent-harness doctor`.",
			"Move domain agents/commands/skills into an overlay pack at .vh-agent-harness/overlays/<name>/ " +
				"and select it under `overlays:` in .vh-agent-harness/vh-harness-profile.yml, then re-run " +
				"`vh-agent-harness update`.",
		}
	default: // installed
		var steps []string
		if !st.HasMission {
			steps = append(steps, "Describe this project: "+
				"`vh-agent-harness example .vh-agent-harness/AGENTS.mission.md > .vh-agent-harness/AGENTS.mission.md`, "+
				"fill in mission/architecture/product rules, then `vh-agent-harness update` "+
				"(composes the agent-facing AGENTS.md = AGENTS.core.md + your mission).")
		}
		if len(st.Overlays) == 0 {
			steps = append(steps, "Add project-specific agents/commands/skills via an overlay pack: "+
				"create .vh-agent-harness/overlays/<name>/ with agents/<name>.md + opencode-append.jsonc "+
				"(and optional permission-pack.jsonc), list `<name>` under `overlays:` in "+
				".vh-agent-harness/vh-harness-profile.yml, then `vh-agent-harness update`. The update "+
				"command resolves overlay agent permissions and delegateFrom edges from each active "+
				"pack's permission-pack.jsonc automatically (no separate step). See `/harness` for "+
				"the full recipe; `vh-agent-harness example` for a pack skeleton.")
		} else {
			steps = append(steps, "Active overlays: "+strings.Join(st.Overlays, ", ")+
				" (each resolves from a project-local pack under .vh-agent-harness/overlays/, "+
				"falling back to a pack shipped in the binary). Edit a project-local pack's sources "+
				"(agents/<name>.md, opencode-append.jsonc, optional permission-pack.jsonc) and run "+
				"`vh-agent-harness update` to apply — it renders the pack into .opencode/ AND "+
				"resolves overlay agent permissions + delegateFrom edges from each active pack's "+
				"permission-pack.jsonc. See `/harness` for the full recipe.")
		}
		if slices.Contains(st.Overlays, "auto-classifier-pilot") {
			steps = append(steps, "Auto-classifier active: configure `.opencode/repo-configs/auto-gate-config.json` "+
				"(set `mode`) and optionally `auto-gate-llm.json` (LLM endpoint/model). Run "+
				"`vh-agent-harness overlay docs auto-classifier-pilot` for the full configuration reference. "+
				"Verify config health with `vh-agent-harness doctor`.")
		}
		// UNGATED discovery hint (incident 2026-08-06): surface shipped (embedded)
		// packs that are available but NOT yet selected, so a coordinator or
		// operator trying to enable one learns it EXISTS rather than authorizing
		// a rebuild-from-scratch on the false conclusion it does not. This hint
		// is unconditional in the installed phase — it renders even when the
		// profile selects nothing — and points at the discovery + enable
		// commands. `overlay list` is the full table (source + status).
		if avail := unselectedEmbeddedPacks(st.ProjectRoot); len(avail) > 0 {
			steps = append(steps, "Shipped packs available but not selected: "+
				strings.Join(avail, ", ")+
				". Run `vh-agent-harness overlay list` for the full table (source + status), "+
				"or `vh-agent-harness overlay docs <name>` to read a pack's README before "+
				"enabling it under `overlays:` in .vh-agent-harness/vh-harness-profile.yml.")
		}
		steps = append(steps, "Choose your agent roster in .vh-agent-harness/vh-harness-profile.yml: "+
			"`profile:` is the preset enum (`minimal`/`coordination`/`web` → the 8-agent baseline "+
			"only; `supervised` → baseline + the gated-commit and debate clusters); `capabilities:` "+
			"unions explicit capability IDs (e.g. `core/release`) onto the preset (adds, never replaces). "+
			"`modules:` is deprecated — a non-empty `modules:` warns on every `update`/`doctor`, so "+
			"migrate to `profile:` + `capabilities:`. The shipped `release` pack is selectable the same "+
			"two ways: `capabilities: [core/release]` OR `overlays: [release]` (both converge). Run "+
			"`vh-agent-harness update` after editing.")
		// Commit-review selector step (truth-in-guidance), derived from the real
		// roster state (guide_roster.go): under a compiled roster a seat with no
		// model either inherits the session model (fallback selected — no
		// selector needed, no refusal) or is refused until its selector carries a
		// model id; without one the orchestrator refuses every dispatch while an
		// ACTIVE leaf's model file is empty. The step is omitted when every
		// active seat is already covered, and gated on the reviewer panel
		// actually being rendered here so a roster without commit review does not
		// show a step it cannot act on. printNextStepsFooter shares this list, so
		// the install/update footers say the same.
		if step, needed := reviewerModelStep(st.ProjectRoot); needed {
			steps = append(steps, step)
		}
		if st.RuntimeBackend == "host-shell" || st.RuntimeBackend == "" {
			steps = append(steps, "Runtime is host-shell (commands run on the host). To run in a container or via "+
				"your own wrapper, edit .vh-agent-harness/run-shape.yml: `backend: docker-compose` "+
				"(docker_compose also accepted; set compose_file/default_service) OR `backend: proxy` + "+
				"`proxy_command: [\"./dev.sh\", \"exec\"]` to delegate to an existing script.")
		}
		steps = append(steps,
			"Project deny-rules go in .opencode/repo-configs/forbidden-patterns.project.js "+
				"(import builders from ./forbidden-patterns.core.js; every rule needs a `why`).",
			"After editing config or installing a new binary: `vh-agent-harness update` (preview with "+
				"`vh-agent-harness update --dry-run`; managed files refreshed, project-owned preserved; "+
				"armed-file conflicts are recorded — see `vh-agent-harness proposals`). "+
				// The allowlist location is the masked display form resolved from the
				// binary's own user-config resolver (resolver.UserConfigDisplayPath,
				// via fleetAllowlistDisplay): $XDG_CONFIG_HOME/... or ~/.config/...,
				// never a raw home directory.
				"Across many repositories: `vh-agent-harness fleet preview` then `fleet apply` over the "+
				fmt.Sprintf("allowlist at %s (never written by the harness).", fleetAllowlistPathDisplay()),
			"Stale project_owned seed (CLAUDE.md/Makefile)? They are seeded ONCE then preserved, so `update` "+
				"will NOT push a template fix into an existing copy. Re-seed manually: `rm <file>` then "+
				"`vh-agent-harness update` (warning: this loses local edits — back the file up first).",
			"Verify health anytime: `vh-agent-harness doctor`.",
			"Pack documentation: run `vh-agent-harness overlay docs <name>` to read any "+
				"overlay pack's README (configuration reference, enablement steps) — embedded, "+
				"project-local, selected or not — directly from the resolved pack.",
		)
		return steps
	}
}

// writeGuide renders the human/agent-readable guide.
func writeGuide(out io.Writer, st harnessState, steps []string) {
	fmt.Fprintln(out, "vh-agent-harness — a repo-resident AI agent harness.")
	fmt.Fprintln(out, "All harness config lives under .vh-agent-harness/; the agent-facing files are the")
	fmt.Fprintln(out, "composed AGENTS.md and CLAUDE.md at the repo root.")
	fmt.Fprintln(out)

	fmt.Fprintln(out, "State:")
	switch st.Phase {
	case phaseGreenfield:
		fmt.Fprintln(out, "  phase:    greenfield (no harness installed here)")
	case phaseAdoptable:
		fmt.Fprintln(out, "  phase:    adoptable (existing .opencode, not yet managed by vh-agent-harness)")
	default:
		fmt.Fprintln(out, "  phase:    installed")
		fmt.Fprintf(out, "  root:     %s\n", st.ProjectRoot)
		if st.RuntimeBackend != "" {
			fmt.Fprintf(out, "  runtime:  %s\n", st.RuntimeBackend)
		}
		if len(st.Overlays) > 0 {
			fmt.Fprintf(out, "  overlays: %s\n", strings.Join(st.Overlays, ", "))
		} else {
			fmt.Fprintln(out, "  overlays: (none)")
		}
		fmt.Fprintf(out, "  mission:  %s\n", yesNo(st.HasMission, "AGENTS.mission.md present", "not yet written"))
		// Retained body-only leaf prompt (reviewer roster): one line, only
		// while a copy the harness generated sits at the path and the applied
		// roster declares no seat. guide renders nothing here — it reads the
		// applied artifact and the origin-hash ledger only.
		if retained := guideRetainedLeafPromptState(st.ProjectRoot); retained != "" {
			fmt.Fprintf(out, "  leaf-prompt: %s\n", retained)
		}
	}
	fmt.Fprintln(out)

	// Progressive disclosure (Slice 3): for an installed harness, summarize what
	// the consumer actually received (live counts of the rendered agent/skill/
	// command trees) and — when the mission is not yet written — point at the
	// single highest-leverage first task. Counts come from os.ReadDir on what is
	// currently on disk under .opencode/; this deliberately avoids seamInventory()
	// (which would force a costly render). Missing dirs (os.ErrNotExist) count 0.
	if st.Phase == phaseInstalled {
		fmt.Fprintf(out, "You have: agents %d · skills %d · commands %d\n",
			countDirEntries(filepath.Join(st.ProjectRoot, ".opencode", "agents")),
			countDirEntries(filepath.Join(st.ProjectRoot, ".opencode", "skills")),
			countDirEntries(filepath.Join(st.ProjectRoot, ".opencode", "commands")))
		if !st.HasMission {
			fmt.Fprintln(out, "First: write .vh-agent-harness/AGENTS.mission.md then vh-agent-harness update.")
		}
		fmt.Fprintln(out)
	}

	fmt.Fprintln(out, "Next steps:")
	for i, s := range steps {
		fmt.Fprintf(out, "  %d. %s\n", i+1, s)
	}
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Extending the harness? `/harness` is the full add-an-agent / add-command /")
	fmt.Fprintln(out, "add-skill recipe and overlay anatomy; `vh-agent-harness example` lists")
	fmt.Fprintln(out, "configurable files plus a pack skeleton. `vh-agent-harness overlay new <name>`")
	fmt.Fprintln(out, "scaffolds a pack skeleton in one command.")
	// Skill-cache staleness (D1): after `update` adds/changes skills under
	// .opencode/skills/, a running opencode session will not see them until it is
	// restarted (opencode caches the skill list per-process). `vh-agent-harness
	// skill list` / `skill validate` inspect the rendered skills on disk; that
	// read is always fresh, but opencode's own in-process cache is not.
	fmt.Fprintln(out, "Added or changed skills? Restart opencode to pick them up — opencode caches the")
	fmt.Fprintln(out, "skill list per-process, so only a restart sees new .opencode/skills/ entries.")
	fmt.Fprintln(out, "Inspect rendered skills anytime with `vh-agent-harness skill list` / `skill validate`.")
	// Binary subcommands vs OpenCode slash-commands (Slice 3): new consumers
	// conflate `vh-agent-harness <cmd>` (a binary subcommand, runnable in any
	// shell) with `/<cmd>` (an agent slash-command, only inside an OpenCode
	// session). This 2-line note disambiguates so a first-run agent picks the
	// right surface instead of guessing.
	fmt.Fprintln(out, "vh-agent-harness <cmd> = binary subcommand (runs anywhere); /<cmd> = agent")
	fmt.Fprintln(out, "slash-command (inside an OpenCode session only).")
}

func yesNo(b bool, yes, no string) string {
	if b {
		return yes
	}
	return no
}

func isRegularFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// commitReviewRendered reports whether the commit-reviewer panel is rendered in
// this install, detected by the presence of its first leaf prompt under
// .opencode/agents/. It gates the reviewer-model step in nextSteps so a roster
// without commit review never shows that step. It tolerates a root that does
// not exist (every Stat error reads as "not rendered").
func commitReviewRendered(root string) bool {
	return isRegularFile(filepath.Join(root, ".opencode", "agents", "commit-reviewer-a.md"))
}

func isExistingDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// countDirEntries counts the live entries in dir, returning 0 when the
// directory does not exist or cannot be read. It is the cheap path for
// summarizing what the harness has rendered on disk under .opencode/ without
// forcing a costly seam render (seamInventory would walk every template).
// os.ErrNotExist is the expected case for a fresh install with no overlay
// content yet, so it (and any other read error) counts as 0 — the guide never
// fails the whole output on the summary line.
func countDirEntries(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			// Unreadable-but-present dir or permission error: count 0 rather
			// than abort. os.ErrNotExist is the documented expected path above.
		}
		return 0
	}
	return len(entries)
}

// printDryRunPlan renders a --dry-run preview of an install/update: what WOULD
// change, with nothing written. It foregrounds the decision-relevant outcomes
// (new files seeded, your files preserved, armed-config reconciles, and any
// conflicts) and lists EVERY path the apply would touch — including the
// destructive managed-overwrite set — path-by-path, so an operator or agent can
// judge safety at a glance before applying.
//
// Surface-at-friction (researches/decisions/2026-08-04-capability-discovery-
// audit.md §6 entry 1): the overwrite set is the ONLY destructive category, and
// substrate.ActionManagedOverwrite fires ONLY when live bytes differ from the
// corpus (drift) or the file is absent — byte-identical files route to
// ActionManagedNoop, and consumer-edited authored files route to
// ActionManagedDiverged (origin-hash: preserved, not overwritten). So the
// overwrite set is exactly the destructive set and is bounded (NOT bulk/noisy);
// collapsing it to a count hid the very paths an operator needs to approve
// safely (incident 2026-08-06: an approved "11 generic managed file(s)" preview
// reverted a 199-line skill + a version bump because no path was visible).
// Listing the paths is correct and safe.
func printDryRunPlan(out io.Writer, verb, target string, report *substrate.ApplyReport) {
	fmt.Fprintf(out, "DRY RUN — %s plan for %s\n", verb, target)
	fmt.Fprintln(out, "Nothing was written (lineage, run-shape seed, and AGENTS.md compose were skipped).")
	fmt.Fprintln(out, summarizeOutcomes(report.Outcomes))
	fmt.Fprintln(out)

	byAction := map[substrate.FileAction][]string{}
	managedNoop := 0
	for _, o := range report.Outcomes {
		if o.Action == substrate.ActionManagedNoop {
			managedNoop++
			continue
		}
		byAction[o.Action] = append(byAction[o.Action], o.Path)
	}
	section := func(title string, act substrate.FileAction) {
		paths := byAction[act]
		if len(paths) == 0 {
			return
		}
		fmt.Fprintf(out, "%s (%d):\n", title, len(paths))
		for _, p := range paths {
			fmt.Fprintf(out, "  %s\n", p)
		}
	}
	section("Would SEED — new project file, written once then yours", substrate.ActionProjectSeeded)
	section("Would PRESERVE — your file, left untouched", substrate.ActionProjectPreserved)
	// Origin-hash update sync: a consumer hand-edit to an AUTHORED managed file
	// (on-disk diverged from the platform's recorded origin hash) is preserved,
	// not overwritten. This is a non-destructive outcome (like project-preserved)
	// and is surfaced path-by-path so the operator sees exactly which managed
	// edits survived the update.
	section("Would PRESERVE (consumer-edited managed) — your hand-edits to a managed file, left untouched (origin-hash: ownership transferred)", substrate.ActionManagedDiverged)
	if divergedPaths := byAction[substrate.ActionManagedDiverged]; len(divergedPaths) > 0 {
		fmt.Fprintf(out, "  %d managed file(s) above diverge from the platform's last-recorded origin hash,\n", len(divergedPaths))
		fmt.Fprintln(out, "  so `update` PRESERVED your edits instead of overwriting them. To re-baseline")
		fmt.Fprintln(out, "  (accept the platform's new version for one path), run")
		fmt.Fprintln(out, "  `vh-agent-harness accept-platform <path>` — it writes the platform bytes and")
		fmt.Fprintln(out, "  advances the origin (live-first, then sidecar atomic rename); you do NOT edit")
		fmt.Fprintln(out, "  origin-hashes.json (it is")
		fmt.Fprintln(out, "  binary-owned). Deleting the FILE alone will NOT work (a deleted managed file")
		fmt.Fprintln(out, "  is also preserved as consumer-deleted, not re-seeded).")
		fmt.Fprintln(out, "  To keep an edit durable, route by shape: an overlay pack")
		fmt.Fprintln(out, "  (.vh-agent-harness/overlays/<pack>/) fits NEW paths only —")
		fmt.Fprintln(out, "  a pack cannot shadow a builtin at the same path; an edit at an")
		fmt.Fprintln(out, "  EXISTING rendered path needs a project_owned override in")
		fmt.Fprintln(out, "  .vh-agent-harness/harness-ownership.yml")
		fmt.Fprintln(out, "  (re-check and re-apply your changes after each update; runbook:")
		fmt.Fprintln(out, "  `vh-agent-harness docs preserved-managed-reconciliation`).")
		fmt.Fprintln(out, "  Inspect exact bytes with `vh-agent-harness diff`.")
	}
	section("Would RECONCILE — armed config, schema-merged", substrate.ActionArmedMerged)
	section("CONFLICT — armed config needs a decision, NOT written", substrate.ActionArmedProposal)
	// The destructive category, now listed path-by-path (was count-only). Every
	// path here is one `update` would force-revert to the canonical corpus.
	section("Would OVERWRITE — managed file(s) force-refreshed from the canonical corpus (DESTRUCTIVE: local edits discarded)", substrate.ActionManagedOverwrite)
	if overwritePaths := byAction[substrate.ActionManagedOverwrite]; len(overwritePaths) > 0 {
		// With origin-hash, an authored managed file the consumer edited is
		// PRESERVED (see the PRESERVE section above), NOT reverted — so this
		// overwrite set is unedited/bit-rot authored files (on-disk still
		// matches the recorded origin) plus regenerated files the platform
		// rewrites canonically each apply (allowed-commands.js). The advisory
		// routes the regenerated-file case to its non-destructive alternative.
		fmt.Fprintln(out, "  A consumer hand-edit to an AUTHORED managed file is preserved (see PRESERVE")
		fmt.Fprintln(out, "  above), not reverted here. This overwrite set is unedited/bit-rot files plus")
		fmt.Fprintln(out, "  regenerated files (allowed-commands.js). To preserve custom deny-rules that")
		fmt.Fprintln(out, "  allowed-commands.js would discard, use")
		fmt.Fprintln(out, "  .opencode/repo-configs/forbidden-patterns.project.js. Inspect the exact bytes")
		fmt.Fprintln(out, "  first with `vh-agent-harness diff`.")
	}
	if managedNoop > 0 {
		fmt.Fprintf(out, "Already current — %d managed file(s) byte-identical to the corpus (no write).\n", managedNoop)
	}
	if sp := summarizeProposals(report.Proposals); sp != "" {
		fmt.Fprintln(out, sp)
	}
	// Preserved orphan overlay skills (P1-LINEAGE-002). These are
	// previously-rendered skill files whose overlay SOURCE has since been
	// removed; the renderer deliberately does NOT delete them, so they are
	// surfaced here for operator visibility. Report-only — nothing is written
	// or deleted by this command.
	if n := len(report.Orphans); n > 0 {
		fmt.Fprintf(out, "\nPRESERVED ORPHAN SKILL FILE(S) — %d previously-rendered overlay skill file(s) whose source was removed; left in place (report-only, NOT deleted):\n", n)
		for _, o := range report.Orphans {
			fmt.Fprintf(out, "  %s  [%s, from pack %q, source %q]\n", o.DestinationPath, o.DestinationState, o.OverlayPack, o.SourceRelativePath)
		}
		fmt.Fprintln(out, "Remove the file listed above if you no longer want it; remove the whole skill directory only after verifying EVERY file in it is orphaned. Or restore the overlay source to clear this notice.")
	}
	fmt.Fprintf(out, "\nRe-run `vh-agent-harness %s` without --dry-run to apply.\n", verb)
}

// printNextStepsFooter appends a short, state-aware "Next steps" block after an
// install/update so the operating agent always knows what to do next without a
// separate `guide` call.
func printNextStepsFooter(out io.Writer, target string) {
	steps := nextSteps(detectHarnessState(target))
	if len(steps) == 0 {
		return
	}
	fmt.Fprintln(out, "\nNext steps (`vh-agent-harness guide` for detail):")
	for i, s := range steps {
		fmt.Fprintf(out, "  %d. %s\n", i+1, s)
	}
}
