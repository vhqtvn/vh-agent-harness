package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	corpus "github.com/vhqtvn/vh-agent-harness"
	"github.com/vhqtvn/vh-agent-harness/internal/jsonc"
	"github.com/vhqtvn/vh-agent-harness/internal/lineage"
	"github.com/vhqtvn/vh-agent-harness/internal/managedfile"
	"github.com/vhqtvn/vh-agent-harness/internal/originhash"
	"github.com/vhqtvn/vh-agent-harness/internal/ownership"
	"github.com/vhqtvn/vh-agent-harness/internal/permconfig"
	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
	"github.com/vhqtvn/vh-agent-harness/internal/schema"
	"github.com/vhqtvn/vh-agent-harness/internal/substrate"
)

// doctorCmd is the SEAM health report (Slice 2). It is the authoritative lint +
// integrity surface for a seam-installed tree and validates the four authority
// surfaces the seam owns:
//
//  1. lineage (S1): the .vh-agent-harness/lineage.yml record is present and
//     parseable (absent => WARN not-installed, unparseable/leaked => FAIL).
//  2. armed-schema: every platform_armed file present in the live tree is
//     schema-conformant (the authoritative lint; update reconciles, doctor lints).
//     A missing armed file is a WARN (it will be re-seeded on the next update).
//  3. managed-drift: every platform_managed file's live bytes equal the staged
//     (re-rendered) bytes. Drift or absence is a FAIL (run `vh-agent-harness update`).
//     A managed path holding an entry that is not a regular file (a symbolic
//     link, directory, named pipe, socket or device) is a FAIL naming the path
//     and the kind; every live path is inspected before anything opens it
//     (readLiveEntry), so a named pipe there is reported, never blocked on.
//  4. environment: node is on PATH (shell-guard readiness) and the shell-guard
//     eval.js bridge is present in the live tree.
//
// WARNs do not fail the command; FAILs do. The validated mechanisms (ownership
// classifier, schema registry, lineage, capability/hooks readiness) are carried
// here without being rewritten: doctor reads lineage the seam wrote, lints armed
// files via the schema registry, and re-derives managed bytes via the renderer.
//
// This replaces the legacy manifest+drift+copier-answers doctor. The legacy
// manifest path (preflight) is unchanged; manifest convergence is a later slice.
var doctorCmd = &cobra.Command{
	Use:           "doctor",
	Short:         "Diagnose seam-installed harness health (lineage + armed + drift + env + skills)",
	SilenceUsage:  true,
	SilenceErrors: true,
	Long: `Detailed seam health diagnosis (read-only). Reports:

  lineage         .vh-agent-harness/lineage.yml present + parseable     FAIL if leaked/unparseable
  armed-schema    every platform_armed file schema-conformant           FAIL if schema-invalid
  managed-drift   every platform_managed file matches re-rendered bytes  FAIL if drifted/missing; WARN if a preserved consumer edit lags the corpus (preserved-stale-vs-corpus)
  agents-composition root AGENTS.md matches composed core+mission body  WARN if drifted/absent (SKIP when no mission source)
  overlay-perm    active overlay permission-packs resolved in opencode.jsonc FAIL if resolver not run
  capability-coherence gated-commit selection vs live wiring coherent      WARN if selected-but-unwired; INFO residue/unreadable (advisory only; NEVER FAIL)
  environment     node on PATH + shell-guard eval.js present             FAIL if missing
  config-refs     {file:...} refs resolve; empty agent-model files       FAIL if missing ref / WARN if empty
  review-roster   compiled review roster: effective seats, per-key provenance, applied vs desired  FAIL if roster inputs invalid / artifact unreadable (or a directory at its path) or inconsistent; WARN if stale / unapplied / inputs changed since the last apply / operator-preference difference (user layer); PASS applied = desired; OMITTED (no section) when no compiled roster is on disk (and nothing unreadable sits at its path) and core/review-roster is unselected
  gitignore       harness-written dirs (.opencode/state…, __pycache__) ignored WARN if not ignored
  auto-classifier auto-classifier-pilot overlay config shapes valid      FAIL if present-but-invalid
  auto-gate-ignore never-commit auto-gate paths tracked/ignored properly  FAIL if tracked/exposed/literal-key; WARN if missing/non-portable
  skills          every rendered skill's SKILL.md frontmatter valid       FAIL if invalid
  subagent-depth  effective merged subagent_depth >= delegation minimum  WARN if unset/too low
  defer-liveness  open defer/errata cards contradict no released claim     FAIL if open card contradicts a present note
  staged-errata-content staged errata correction present in release note   FAIL if staged card content missing from the about-to-release note; FAIL if a selected staged card is degraded/uncheckable (shape), or an errata card file is registry-undecodable (status unknown; clean the card or withdraw from staging); execution-era keys are accepted only at their canonical EMPTY state (the sanctioned restage output), and a whitespace-padded staged_path is refused
  behavioral-closure closeout declarations internally consistent  FAIL if verdict:proven claimed without a proven crux result; FAIL if interaction_touching:true receipt missing/incomplete/mechanism-as-proven
  dev-stale-embed binary's embedded corpus vs checkout's templates/core  WARN if differs (source checkout only; consumers see nothing)
  f1-envelope     committed f1-synthesis-envelope projections structurally consistent  FAIL if unknown enum / missing family / dangling cross-ref / digest mismatch
  f1-f2-consistency F1→F2 emit-boundary digest-binding consistent  FAIL if F2 view drifted / missing binding / foreign field
  f2-pairs        F2 canonical+MD pairs structurally consistent  FAIL if pair incomplete / digest mismatch / stale projection
  head-progress   last N successful closeouts advanced HEAD  WARN if post_commit_head flatlined across N closeouts (Pattern 4); SKIP greenfield
  complexity-advisory repo-snapshot scan of nominated files    WARN if candidates above threshold (advisory only; NEVER FAIL)
  recurrence-state canonical recurrence groups + defects       WARN if malformed/conflicts/uncollapsed; INFO clean; SKIP none
  exec-sandbox-floor exec-sandbox grant carried w/o a floor     WARN if grant carried and no floor resolves (advisory only; NEVER FAIL)
  shipped-pilots  shipped default-on overlay pilot enablement    INFO if advisory orphan (deselected pilot with stale files); PASS otherwise; SKIP not installed
  closeout-reach  ledger reconciles with branch reachability     WARN if committed entry post_commit_head unreachable from any branch; INFO if unledgered branch commits; SKIP greenfield
  redlines        private-redlines registry hygiene (applicability-gated) FAIL if sensitive registry tracked/unignored; WARN if unreadable/insecure-mode; PASS with opaque binding ids; OMITTED (no section) when no registry
  dead-grants     per-agent grants reachable past the shell-guard engine   FAIL if a dead allow/ask grant exists (an ask is an interaction promise that can never fire); INFO if only redundant dead deny grants; SKIP no opencode.jsonc — Grants denied only by project-owned forbidden-pattern rules are out of scope and not counted here.
  cohort-links    installed .opencode/ JS tree ES-module link integrity   FAIL if a proven broken import edge touches the active platform set (importer or provider currently renders — includes preserved/diverged platform files; blocks release G0c); WARN if adopter-internal proven edges or unknown findings (dynamic imports, unsupported syntax — unknown never FAILs); SKIP uninitialized — link integrity only; behavior of preserved files is not verified
  output-cap-pack a shipped output-cap overlay pack is configured for but not in effect  WARN if a matching provider/model is configured and the pack is neither selected nor installed (detect-and-suggest with the remedy; advisory only; NEVER FAIL); INFO if the pack is deselected but its plugin is still installed; SKIP if the pack is selected, nothing matches, or the project opted out

When the pause-on-new-work sentinel (.opencode/state/pause-new-work.json, or
its OPENCODE_STATE_ROOT location) is present, one informational "note:" line
reports it: the state, engaged_at, age and reason. It is advisory only — never
a FAIL, never counted, absent from --json. Nothing is printed when the sentinel
is absent, unless the harness install itself cannot be located (a malformed
run-shape.yml): the line then says the state could not be determined. A paused
repo is not an unhealthy repo.

Exits non-zero if any FAIL is found. WARNs (armed file absent, lineage absent)
do not fail. This is the seam doctor surface; the legacy manifest model is
unchanged and converges in a later slice.`,
	Args: cobra.NoArgs,
	RunE: runDoctor,
}

// doctorTargetFlag lets tests/CI point doctor at a target other than cwd.
var doctorTargetFlag string

// doctorJSONFlag (--json) switches doctor to a machine-readable per-check JSON
// report. It exists for the release-tag wrapper's release-context routing
// (historical-M verification): the wrapper runs doctor twice — once against the
// ORIGINAL checkout (control run) and once against the detached verification
// worktree at M via --target (target run) — and merges the two per-check
// verdicts using the release-context class each check carries here. Human
// output is preserved byte-identically when the flag is absent.
var doctorJSONFlag bool

func init() {
	doctorCmd.Flags().StringVarP(&doctorTargetFlag, "target", "o", "",
		"target directory (default: current directory)")
	doctorCmd.Flags().BoolVar(&doctorJSONFlag, "json", false,
		"emit a machine-readable per-check JSON report (for wrapper release-context routing) instead of the human report")
}

// ---- Release-context routing (target/control classes per check) -----------
//
// When the release-tag wrapper verifies a HISTORICAL manifest commit M (HEAD
// has advanced past M), doctor fidelity requires that every registered check
// be evaluated against the right input surface:
//
//   - target: the check reads TRACKED declarations (committed files). Its
//     verdict is taken from the target run (the verification worktree at M) —
//     a defect that existed at M and was repaired at H must still refuse the
//     tag ("defect-at-M repaired-at-H still refuses").
//   - control: the check reads LIVE resources (.local transport, the .git
//     commit-gate ledger, user-global config, the host environment). Its
//     verdict is taken from the control run at the ORIGINAL checkout H (or
//     the real external env). The verification worktree structurally lacks
//     these (the wrapper never copies or symlinks .local into it), so a
//     target-side verdict would be a structural false-FAIL (e.g. defer-liveness
//     row 4 "adopted transport dir was lost") or a silent SKIP — never an
//     honest evaluation.
//   - both: the check reads a MIX of tracked and live surfaces. It must pass
//     in BOTH runs; a FAIL in either refuses the tag.
//
// Advisory semantics are PRESERVED: classes route verdicts, they never
// escalate a WARN/INFO/SKIP into a refusal — only FAIL-tier verdicts refuse,
// exactly like the plain doctor exit contract. An UNCLASSIFIED check (a name
// emitted by doctor but missing from this map) FAILS release-context coverage:
// doctor --json reports coverage_complete:false and a synthetic FAIL entry, so
// a newly added check cannot silently escape release-context routing.
// doctor_json_test.go pins map-vs-emitted completeness.
var doctorReleaseRouting = map[string]string{
	// target — tracked declarations, verdict from the M worktree.
	"lineage":              "target",
	"armed-schema":         "target",
	"agents-composition":   "target",
	"overlay-perm":         "target",
	"capability-coherence": "target",
	"gitignore":            "target",
	"auto-classifier":      "target",
	"skills":               "target",
	"shipped-pilots":       "target",
	"dead-grants":          "target",
	"cohort-links":         "target",
	"f1-envelope":          "target",
	"f1-f2-consistency":    "target",
	"f2-pairs":             "target",
	// both — mixed tracked + live surfaces; must pass in both runs.
	"managed-drift":      "both",
	"auto-gate-ignore":   "both",
	"behavioral-closure": "both",
	"rewrite-parity":     "both",
	"exec-sandbox-floor": "both",
	// control — live resources (env, .local, .git ledger, user config);
	// verdict from the original checkout / real external env.
	"node":           "control",
	"eval.js":        "control",
	"subagent-depth": "control",
	"defer-liveness": "control",
	// config-refs reads the TRACKED opencode.jsonc but its FAIL-tier verdict
	// is dominated by LIVE ref targets: every agent-model {file:} ref points
	// under .local/config/agent-model/ (gitignored, operator-managed, seeded
	// on the live checkout by the seam). A checkout of M structurally lacks
	// .local/, so a target-side verdict is a structural false-FAIL — the same
	// shape as defer-liveness row 4 — and the honest verdict is the control
	// run's. Residual (accepted): a TRACKED ref target (e.g.
	// .opencode/agents/*.md) missing at M and repaired at H is no longer
	// caught by the target run; the corpus's tracked refs are render outputs
	// that move with the same commit as the config, so that shape requires a
	// chore to delete a rendered agent and repair it after M.
	"config-refs": "control",
	// review-roster is conditional (omitted until a compiled roster exists or
	// the compiler is selected): it explains an install's own roster state on
	// the target run, and the same explanation is owed on the control run
	// of a source checkout that opted in.
	"review-roster":         "both",
	"staged-errata-content": "control",
	"dev-stale-embed":       "control",
	"head-progress":         "control",
	"complexity-advisory":   "control",
	"recurrence-state":      "control",
	"closeout-reach":        "control",
	"redlines":              "control",
	// output-cap-pack reads the project config (tracked opencode.jsonc) but a
	// match can come from the LIVE user-level OpenCode config alone, and the
	// pack selection plus the installed plugin copy are live state — the
	// same shape as subagent-depth. It never FAILs, so the class only routes
	// the verdict.
	"output-cap-pack": "control",
}

const (
	releaseClassTarget  = "target"
	releaseClassControl = "control"
	releaseClassBoth    = "both"
)

// doctorJSONCheck is one entry of the --json report.
type doctorJSONCheck struct {
	Name   string `json:"name"`
	Tier   string `json:"tier"`
	Class  string `json:"class"`
	Detail string `json:"detail,omitempty"`
}

// doctorJSONReport is the whole --json envelope.
type doctorJSONReport struct {
	SchemaVersion    int               `json:"schema_version"`
	Checks           []doctorJSONCheck `json:"checks"`
	Unclassified     []string          `json:"unclassified"`
	CoverageComplete bool              `json:"coverage_complete"`
	Problems         int               `json:"problems"`
	Warnings         int               `json:"warnings"`
	Healthy          bool              `json:"healthy"`
}

// doctorTierTokens is the closed tier vocabulary used to distinguish a real
// result line from an indented continuation of a multi-line detail.
var doctorTierTokens = map[string]bool{
	tierPass: true, tierFail: true, tierWarn: true, tierSkip: true, tierInfo: true,
}

// doctorLineCapture intercepts doctor's printed result lines to build the
// per-check report without restructuring the linear print flow. Result lines
// are exactly the "    " + checkResult.String() prints ("%-13s %-4s %s"); a
// line only counts as a result when its second whitespace field is a closed
// tier token, so multi-line details that happen to be indented cannot inject
// fake checks. When suppress is set (--json), nothing is forwarded to the
// underlying writer — the human report is replaced, not appended to.
type doctorLineCapture struct {
	inner    io.Writer
	suppress bool
	results  []checkResult
}

func (w *doctorLineCapture) Write(p []byte) (int, error) {
	for _, line := range strings.Split(string(p), "\n") {
		if !strings.HasPrefix(line, "    ") {
			continue
		}
		f := strings.Fields(line)
		// Accept any plausible result line (name token + closed tier token).
		// Classification/coverage is decided later from the routing map, so an
		// unknown name is RECORDED (and then FAILS coverage) rather than
		// dropped here.
		if len(f) >= 2 && doctorTierTokens[f[1]] {
			w.results = append(w.results, checkResult{
				name:   f[0],
				tier:   f[1],
				detail: strings.Join(f[2:], " "),
			})
		}
	}
	if w.suppress {
		return len(p), nil
	}
	return w.inner.Write(p)
}

// buildDoctorJSONReport assembles the --json envelope from the captured
// per-check results. Unclassified names (emitted but absent from
// doctorReleaseRouting) produce coverage_complete:false plus a synthetic FAIL
// entry and increment Problems — an unknown check cannot silently escape
// release-context routing.
func buildDoctorJSONReport(results []checkResult, problems, warns int) doctorJSONReport {
	rep := doctorJSONReport{
		SchemaVersion:    1,
		Checks:           make([]doctorJSONCheck, 0, len(results)),
		CoverageComplete: true,
		Problems:         problems,
		Warnings:         warns,
		Healthy:          problems == 0,
	}
	for _, r := range results {
		class := doctorReleaseRouting[r.name]
		if class == "" {
			rep.Unclassified = append(rep.Unclassified, r.name)
			rep.CoverageComplete = false
		}
		rep.Checks = append(rep.Checks, doctorJSONCheck{
			Name:   r.name,
			Tier:   r.tier,
			Class:  class,
			Detail: r.detail,
		})
	}
	if !rep.CoverageComplete {
		rep.Checks = append(rep.Checks, doctorJSONCheck{
			Name:   "release-context-coverage",
			Tier:   tierFail,
			Class:  releaseClassControl,
			Detail: "unclassified doctor check(s): " + strings.Join(rep.Unclassified, ", "),
		})
		rep.Problems++
		rep.Healthy = false
	}
	return rep
}

func runDoctor(cmd *cobra.Command, _ []string) (err error) {
	// doctor runs with SilenceErrors:true. Its normal failure path returns
	// errSilent (problems>0), which reportRunErrToStderr skips so the already-
	// printed UNHEALTHY report is the only output. A genuine runtime error
	// (getcwd/resolve-target, or any future classify-time failure) is printed to
	// stderr here so it is not silently swallowed into a bare non-zero exit.
	defer func() { reportRunErrToStderr(cmd, err) }()

	out := cmd.OutOrStdout()

	// --json: intercept result lines (suppressed forwarding) so the per-check
	// report can be emitted as JSON at the end. Without the flag the capture
	// writer is a pass-through — human output stays byte-identical.
	capw := &doctorLineCapture{inner: out, suppress: doctorJSONFlag}
	out = capw

	target := doctorTargetFlag
	if target == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("getcwd: %w", err)
		}
		target = cwd
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return fmt.Errorf("resolve target: %w", err)
	}

	// The harness profile is an input to the checks below — armed-schema lints
	// it with an ordinary read, and every render reads it — so it is inspected
	// BEFORE any check runs: an entry at its path that is not a regular file
	// (a named pipe among them; an open on one blocks until a writer appears)
	// refuses the whole run here with the path, the kind and the remedy, and
	// no check blocks on the entry. A regular file or nothing at all is the
	// only outcome that proceeds.
	if perr := profileRefusal(readLiveProfile(abs)); perr != nil {
		return fmt.Errorf("doctor: %w", perr)
	}

	// Compute the dogfood-local staleness signal ONCE. It is meaningful ONLY in
	// a source checkout (the harness's own repo, where the binary's embedded
	// corpus can diverge from the on-disk templates/core). Consumers hit
	// freshnessNotApplicable and see no new diagnostic. Reused by the
	// managed-drift qualifier (so its "in sync" is never printed unqualified
	// when dev-stale) and by the dedicated dev-stale-embed section below.
	freshness := checkCorpusFreshness(abs)

	problems := 0
	warns := 0

	fmt.Fprintln(out, "doctor:")

	// 1. Lineage (S1 authority).
	fmt.Fprintln(out, "  lineage:")
	lr := checkSeamLineage(abs)
	fmt.Fprintln(out, "    "+lr.String())
	applyTier(lr.tier, &problems, &warns)

	// 2. Armed-schema (authoritative lint over platform_armed live files).
	fmt.Fprintln(out, "  armed-schema:")
	ar := checkArmedSchema(abs)
	fmt.Fprintln(out, "    "+ar.String())
	applyTier(ar.tier, &problems, &warns)

	// 3. Managed-drift (re-render staging, byte-compare every managed path).
	fmt.Fprintln(out, "  managed-drift:")
	var driftRoster managedDriftRoster
	dr := checkManagedDriftWithRoster(abs, &driftRoster)
	// Qualify the detail when dev-stale so it never prints an unqualified
	// "in sync" against a checkout whose templates/core differs from the
	// binary's embedded corpus (the circular-drift-check finding). The tier is
	// unchanged: real drift still FAILs; a byte-match still passes.
	dr = qualifyManagedDriftOnDevStale(dr, freshness)
	fmt.Fprintln(out, "    "+dr.String())
	applyTier(dr.tier, &problems, &warns)

	// 3b. agents-composition (WARN-only observability over the unified AGENTS.md).
	//     When a project has adopted the core/mission split (a
	//     .vh-agent-harness/AGENTS.mission.md source is present), the root
	//     AGENTS.md is a generated artifact and should track the composed
	//     (AGENTS.core.md + AGENTS.mission.md) body. This check recomposes that
	//     body via the SAME helper the seam write path uses and WARNs (NEVER
	//     FAILs) when the live root AGENTS.md differs — read-only observability
	//     over a project_owned file, so it carries zero disruption risk. A legacy
	//     consumer with no mission source SKIPs (the unified AGENTS.md is
	//     legitimately hand-edited there). This does NOT change root AGENTS.md
	//     ownership; it only observes.
	fmt.Fprintln(out, "  agents-composition:")
	acr := checkAgentsComposition(abs)
	fmt.Fprintln(out, "    "+acr.String())
	applyTier(acr.tier, &problems, &warns)

	// 4. Overlay-perm (detection-only honesty check): an active overlay with a
	//    permission-pack.jsonc needs the operator-run node resolver to populate
	//    the pack agents' permission.bash/task blocks + delegateFrom edges in
	//    opencode.jsonc. The Go binary never invokes that resolver, so a freshly
	//    rendered overlay repo is "managed-drift clean" but functionally broken.
	//    This surfaces the broken state as FAIL instead of a silent HEALTHY.
	//    Read-only; core-only repos stay silent (PASS). The architecture fix
	//    (resolver-in-pipeline) is deferred to P2-PIPELINE-001 Slice 2.
	fmt.Fprintln(out, "  overlay-perm:")
	or := checkOverlayPermissionState(abs)
	fmt.Fprintln(out, "    "+or.String())
	applyTier(or.tier, &problems, &warns)

	// 4b. Capability-coherence (advisory, task git-routing-capability-coherence):
	//     compares the resolved core/gated-commit selection against the LIVE
	//     rendered opencode.jsonc wiring (agent blocks + required caller task
	//     edges). Distinguishes coherently-unselected (healthy, no nag) from
	//     selected-but-missing-wiring. tierInfo/tierWarn ONLY — never tierFail;
	//     the enforcing authority is the opencode permission table itself.
	fmt.Fprintln(out, "  capability-coherence:")
	cr2 := checkCapabilityCoherence(abs)
	fmt.Fprintln(out, "    "+cr2.String())
	applyTier(cr2.tier, &problems, &warns)

	// 5. Environment (shell-guard readiness: node + eval.js bridge).
	fmt.Fprintln(out, "  environment:")
	nr := checkNode()
	fmt.Fprintln(out, "    "+nr.String())
	applyTier(nr.tier, &problems, &warns)
	er := checkEvalJS(abs)
	fmt.Fprintln(out, "    "+er.String())
	applyTier(er.tier, &problems, &warns)

	// 6. Config file-refs ({file:...} in opencode.jsonc must resolve; per-agent
	//    model files exist-but-empty are a setup warning).
	fmt.Fprintln(out, "  config-refs:")
	cr := checkConfigRefsWithRoster(abs, driftRoster.err)
	fmt.Fprintln(out, "    "+cr.String())
	applyTier(cr.tier, &problems, &warns)

	// 6b. Review roster (compiled-roster installs only): the effective active
	//     seats with role, lens, model binding and per-key source layer, the
	//     fallback selection, and applied-vs-desired classification. The whole
	//     section is OMITTED when the compiler is not selected and nothing
	//     broken sits at the artifact path, so an install that never opted in
	//     — and has no stray entry there — prints no such section.
	if rr, show := checkReviewRoster(abs, &driftRoster); show {
		fmt.Fprintln(out, "  review-roster:")
		fmt.Fprintln(out, "    "+rr.result.String())
		for _, line := range rr.lines {
			fmt.Fprintln(out, "      "+line)
		}
		applyTier(rr.result.tier, &problems, &warns)
	}

	// 7. Harness-written dirs must be gitignored (WARN): runtime scratch +
	//    Python __pycache__. .gitignore is project_owned, so an adopted/edited
	//    repo can silently commit them; this surfaces it without failing.
	fmt.Fprintln(out, "  gitignore:")
	gr := checkRuntimeStateGitignored(abs)
	fmt.Fprintln(out, "    "+gr.String())
	applyTier(gr.tier, &problems, &warns)

	// 8. Auto-classifier-pilot overlay config shapes (present-but-invalid = FAIL).
	//    Validates the JSON envelope of the overlay's 4 config files (project +
	//    user, plugin + LLM) when present. Absent files are not failures (LLM
	//    config is normally absent; plugin defaults apply). Clean no-op (SKIP)
	//    when the overlay is unselected AND no config files exist.
	fmt.Fprintln(out, "  auto-classifier:")
	ar2 := checkAutoGateConfig(abs)
	fmt.Fprintln(out, "    "+ar2.String())
	applyTier(ar2.tier, &problems, &warns)

	// 9. Auto-gate never-commit paths (auto-gate-llm.json + *.local.json) must
	//    be gitignored, NOT tracked, and protected portably. Detects an exposed
	//    secrets-adjacent LLM file or a tracked never-commit file (FAIL), warns
	//    when protection is missing or only via a non-portable global exclude,
	//    and flags a tracked literal apiKey as a credential incident (FAIL +
	//    rotate guidance). Clean no-op (SKIP) when the overlay is unselected AND
	//    no relevant config files exist (mirrors checkAutoGateConfig's inertness).
	fmt.Fprintln(out, "  auto-gate-ignore:")
	agr := checkAutoGateGitignored(abs)
	fmt.Fprintln(out, "    "+agr.String())
	applyTier(agr.tier, &problems, &warns)

	// 10. Skill validity (Slice 1): every rendered skill's SKILL.md frontmatter
	//     is well-formed (Go-native validator, no python/JS shell-out). A broken
	//     skill definition breaks opencode's skill discovery, so it is a FAIL.
	//     No skills directory at all is SKIP (core-only or not installed).
	fmt.Fprintln(out, "  skills:")
	sr := checkSkillValidity(abs)
	fmt.Fprintln(out, "    "+sr.String())
	applyTier(sr.tier, &problems, &warns)

	// 11. Subagent-depth (OpenCode's subagent nesting cap). OpenCode's new
	//     `subagent_depth` config defaults to 1, which breaks this harness's
	//     multi-level delegation (coordination -> build -> committer; the
	//     solution-brief chain coordination -> researcher -> debate -> planner
	//     -> build -> committer). This read-only check resolves the EFFECTIVE
	//     merged value across project + user/global configs so a user-level
	//     override is honored and never false-flagged missing. WARNs (not
	//     FAILs) when unset/below the required minimum — consistent with the
	//     empty-agent-model WARN, since this is an opt-in environment concern
	//     and FAIL would mark every fresh checkout UNHEALTHY.
	fmt.Fprintln(out, "  subagent-depth:")
	sdr := checkSubagentDepth(abs)
	fmt.Fprintln(out, "    "+sdr.String())
	applyTier(sdr.tier, &problems, &warns)

	// 12. Defer-liveness (§4.3 generic release-readiness gate). Reads open
	//     coordinator task cards (.local/coordinator/tasks/{defer,errata}-*.json)
	//     against released/about-to-release migration notes
	//     (templates/migrations/v*.md) and FAILs when an open card contradicts a
	//     present claim — the miss that left errata-v0120 unresolved across three
	//     releases. Absorbs the former erratum_gate_test.go (a strict superset:
	//     open errata card → FAIL is preserved, generalized to defer cards that
	//     target an existing note). SKIP when either side is absent or git is
	//     unavailable. This is the SAFETY LAYER acting (gates act; registry
	//     informs).
	fmt.Fprintln(out, "  defer-liveness:")
	dlr := checkDeferLiveness(abs)
	fmt.Fprintln(out, "    "+dlr.String())
	applyTier(dlr.tier, &problems, &warns)

	// 13. Staged-errata-content (the THIRD failure mode). defer-liveness (#12)
	//     treats `staged` as closed, but "staged" only means "correction queued"
	//     — it does NOT prove the correction was injected into the about-to-
	//     release note. This check FAILs when a staged errata card's correction
	//     body is absent from the untagged (about-to-release) migration note.
	//     It is the hard stop that turns the four-times-missed v0.12.0 erratum
	//     defect into a machine-enforced block. Composes with #12 and the
	//     `release inject-errata` subcommand: inject flips staged→completed, so
	//     this check sees no staged cards and passes; if inject was forgotten,
	//     the card stays staged and the note lacks the content → FAIL. SKIPs
	//     cleanly when no about-to-release note exists (no imminent release).
	fmt.Fprintln(out, "  staged-errata-content:")
	secr := checkStagedErrataContent(abs)
	fmt.Fprintln(out, "    "+secr.String())
	applyTier(secr.tier, &problems, &warns)

	// 14. Behavioral-closure (the load-bearing-path declaration gate). Scans
	//     durable closeout artifacts (.local/coordinator/reports/**/*.md and
	//     docs/checkpoints/*.md) for the fenced `behavioral-closure`
	//     declaration token and FAILs only on an INTERNALLY INCONSISTENT
	//     declaration — `verdict: proven` claimed without a proven crux
	//     `result:`. This is the safety-layer ACT on the behavioral-completion
	//     pilot: the token makes a declaration honest and non-droppable; it
	//     does NOT prove the cited path executed (docker-gold). Absent token =
	//     PASS (the pilot does not force adoption). Hosted here in doctor
	//     (NOT release_gate.go) so it covers closeouts that never reach a
	//     release; it is independent of the claims kernel. This is the SAFETY
	//     LAYER acting (gates act; coordinator informs).
	//
	//     M-x interaction-reachability receipt: when the author declares
	//     interaction_touching: true, the gate additionally FAILs if the
	//     receipt is missing/incomplete (condition 1) or if
	//     interaction_evidence: mechanism is paired with result: proven
	//     (condition 2 downgrade). Presence-/consistency-based ONLY, never
	//     truth-verified (condition 3). This is the enforcement surface for
	//     the runtime-blindspot class — NOT advisory.
	fmt.Fprintln(out, "  behavioral-closure:")
	bcr := checkBehavioralClosure(abs)
	fmt.Fprintln(out, "    "+bcr.String())
	applyTier(bcr.tier, &problems, &warns)

	// 15. dev-stale-embed (the dogfood-local staleness guard, WARN-only). In a
	//     source checkout, surfaces when the binary's embedded corpus differs
	//     from (or could not be compared against) the checkout's templates/core
	//     — the condition under which a live `update` would be refused and
	//     managed-drift's "in sync" is qualified. WARN-only by construction
	//     (real drift is owned by managed-drift; this never fails the command
	//     on its own). Consumers (not-applicable) see NO new section — the
	//     guard is structurally inert for every consumer.
	if freshness.status != freshnessNotApplicable {
		fmt.Fprintln(out, "  dev-stale-embed:")
		dsr := devStaleCheckResult(freshness)
		fmt.Fprintln(out, "    "+dsr.String())
		applyTier(dsr.tier, &problems, &warns)
	}

	// 16. f1-envelope (the F1 synthesis-envelope STRUCTURAL-consistency
	//     audit). Scans the same durable closeout surfaces as behavioral-
	//     closure (#14) for fenced ```f1-synthesis-envelope JSON projections
	//     and FAILs only when a COMMITTED projection is internally
	//     inconsistent — unknown enum, missing/duplicate family when
	//     applicable, dangling cross-reference, or a semantic_digest that no
	//     longer matches the canonical content. This is the safety-layer ACT
	//     on F1: structural consistency, NOT semantic truth (a passing
	//     projection is internally consistent; it is not thereby proven
	//     true). SKIPs cleanly when no artifact carries a projection (nothing
	//     to audit — this is not "passing an applicable seam"; an applicable
	//     envelope with a missing entry is INCOMPLETE and FAILs).
	fmt.Fprintln(out, "  f1-envelope:")
	f1r := checkF1EnvelopeConsistency(abs)
	fmt.Fprintln(out, "    "+f1r.String())
	applyTier(f1r.tier, &problems, &warns)

	// 17. f1-f2-consistency (the F1→F2 emit-boundary consistency audit).
	//     Scans the same durable closeout surfaces as #16 for fenced
	//     ```f1-synthesis-envelope projections that carry F2-DERIVED view
	//     metadata (an F2-bearing projection) and FAILs when the F1→F2
	//     digest-binding contract is violated: a semantic_digest that no
	//     longer binds the canonical content (F2 drifted it in place),
	//     a missing binding reference (synthesis_cycle_id / entry_ids /
	//     digest), or a foreign field on the f2_view object (content
	//     smuggled past the derived-field allow-list). This is the
	//     safety-layer ACT on the F1→F2 boundary: structural consistency,
	//     NOT semantic truth (a passing F2 view is internally consistent;
	//     it is not thereby proven true). SKIPs cleanly when no projection
	//     carries an f2_view (nothing to audit — F2 rendering is a separate
	//     track and may not have attached view metadata yet).
	fmt.Fprintln(out, "  f1-f2-consistency:")
	f1f2r := checkF1F2Consistency(abs)
	fmt.Fprintln(out, "    "+f1f2r.String())
	applyTier(f1f2r.tier, &problems, &warns)

	// 18. f2-pairs (the F2 canonical+MD pair STRUCTURAL-CONSISTENCY audit).
	//     Scans docs/checkpoints/f2/ for <cycle>.canonical.json + <cycle>.md
	//     pairs and FAILs when a pair is internally inconsistent: incomplete
	//     pair (one member missing), digest mismatch (canonical content
	//     drifted under the same digest), stale projection (MD doesn't match
	//     the deterministic re-render from the canonical sidecar), missing
	//     P-c structure, unverified P-b media, unknown P-a enum, or broken
	//     R5 binding. This is the safety-layer ACT on the F2 pair boundary:
	//     structural consistency, NOT semantic truth (a passing pair is
	//     internally consistent; it is not thereby proven true). SKIPs cleanly
	//     when no F2 pairs exist (nothing to audit — F2 rendering is a
	//     separate track and may not have produced pairs yet).
	fmt.Fprintln(out, "  f2-pairs:")
	f2pr := checkF2PairConsistency(abs)
	fmt.Fprintln(out, "    "+f2pr.String())
	applyTier(f2pr.tier, &problems, &warns)

	// 19. head-progress (the synchronous HEAD-staleness WARN, disposition §4.2
	//     sub-item 2). Reads the durable commit-gate closeout ledger
	//     (.git/commit-gate/closeouts.log) the gate appends to on each closeout
	//     (sub-item 1) and WARNs when the last N successful closeouts all
	//     recorded the SAME post_commit_head (a flatline — closeouts are
	//     "succeeding" but HEAD is not advancing — the canary for the ~6h
	//     commit-freeze symptom, Pattern 4 same-file tangle). WARN-only by
	//     construction: never changes the exit code, never gives the coordinator
	//     authority (§5: gate/doctor act, coordinator reads). Greenfield (not a
	//     git work tree, ledger missing, or < N successful closeouts) is SKIP —
	//     fail-open-safe, exactly like dev-stale-embed #15 (consumers/fresh
	//     checkouts see nothing). This is the SAFETY LAYER INFORMing (doctor
	//     WARNs; it does not block).
	fmt.Fprintln(out, "  head-progress:")
	hpr := checkHeadProgress(abs)
	fmt.Fprintln(out, "    "+hpr.String())
	applyTier(hpr.tier, &problems, &warns)

	// 20. complexity-advisory (staged advisory hybrid — the SAFETY LAYER INFORMs).
	//     Loads the platform_armed complexity-policy.yml, runs the repo-snapshot
	//     scanner over the target, and surfaces nominated candidates (observed >
	//     configured threshold) as a WARNING-ONLY advisory. This is the sacred
	//     invariant: a complexity threshold breach is NEVER a FAIL; it never
	//     increments the problem count and never authorizes a transition. The
	//     check returns tierWarn when candidates exist (advisory surfaced),
	//     tierPass when none, or tierSkip when the policy is absent/disabled.
	//     Greenfield (no policy file) is SKIP, not FAIL.
	fmt.Fprintln(out, "  complexity-advisory:")
	car := checkComplexityAdvisory(abs)
	fmt.Fprintln(out, "    "+car.String())
	applyTier(car.tier, &problems, &warns)

	// 21. recurrence-state (the recurrence-signature diagnostic, INFORMS only).
	//     Surfaces the four diagnostic categories (memo efa53fb, §Placement
	//     "Doctor") over the .local/coordinator/tasks/ card population by
	//     consuming the PURE derivation (internal/memory/recurrence):
	//     (1) canonical recurrence groups — informational identity / symptom
	//     class / observation count; (2) malformed identity — a card's
	//     recurrence block fails a load-bearing shape/consistency check; (3)
	//     conflicting aliases — an ambiguous alias map (conflicting canonical
	//     claims / a cycle Derive had to break); (4) uncollapsed duplicates —
	//     N recurrence-bearing cards sharing an effective_recurrence_id exist
	//     as separate cards (producer dedup bypass — manual/direct writes that
	//     skipped the Slice-3 dedup path). TIERING is advisory-only (NEVER
	//     FAIL): WARN when any defect is found, INFO when recurrence cards
	//     exist and are clean, SKIP when no card carries a recurrence block.
	//     This is the SAFETY LAYER INFORMing (doctor detects + reports; the
	//     release gate, Slice 5, ACTs / fails closed). The uncollapsed-
	//     duplicates check DETECTS producer-bypass; it does NOT enforce merging
	//     (the producer owns writes; the gate owns enforcement).
	fmt.Fprintln(out, "  recurrence-state:")
	rr := checkRecurrenceState(abs)
	fmt.Fprintln(out, "    "+rr.String())
	applyTier(rr.tier, &problems, &warns)

	// 22. exec-sandbox-floor (FIX-3 advisory — the SAFETY LAYER INFORMs).
	//     Surfaces the residual blast radius of the exec-sandbox Level-B grant
	//     when NO exec_sandbox.min_mode floor resolves: the grant ships to
	//     consumers but run-shape.yml is project-owned, so every adopter is
	//     unfloored by default. Fix 1 refuses an explicit --sandbox=off at
	//     runtime; this WARN is the advisory that nudges the operator to durably
	//     floor the repo (add exec_sandbox.min_mode: strict). ADVISORY ONLY:
	//     never increments the problem count, never FAILs doctor. SKIPs cleanly
	//     when no agent carries the grant, when the config is absent/unparseable,
	//     or when a floor resolves (any value, including an explicit opt-out).
	fmt.Fprintln(out, "  exec-sandbox-floor:")
	esfr := checkExecSandboxGrantFloor(abs)
	fmt.Fprintln(out, "    "+esfr.String())
	applyTier(esfr.tier, &problems, &warns)

	// 23. shipped-pilots (gate-2 advisory — opt-out NEVER makes a repo
	//     unhealthy). Surfaces the enablement state of each shipped default-on
	//     overlay pilot (enabled-by-platform-default / disabled-by-consumer-
	//     override / explicitly-selected) and reports advisory orphans (skill
	//     files left on disk from a now-deselected pilot) as tierInfo — NEVER
	//     FAIL. This is the enablement-visibility surface managed-drift cannot
	//     provide (its byte-compare only covers platform_managed paths;
	//     overlay_extension pilot paths are outside its scope).
	fmt.Fprintln(out, "  shipped-pilots:")
	spr := checkShippedPilots(abs)
	fmt.Fprintln(out, "    "+spr.String())
	applyTier(spr.tier, &problems, &warns)

	// 24. closeout-reach (the BOTH-WAYS ledger reachability reconciler — the
	//     SAFETY LAYER INFORMs). Reconciles the durable commit-gate closeout
	//     ledger (.git/commit-gate/closeouts.log) against branch reachability
	//     in two directions: (dir-1, WARN) a committed entry whose
	//     post_commit_head is NOT reachable from any branch (orphaned — the
	//     operator git-reset escape hatch moved the branch away after the gate
	//     recorded the commit; the object may still exist but no branch tip
	//     reaches it); (dir-2, INFO/advisory) a commit reachable on the current
	//     branch with NO ledger entry (work that landed unrecorded — e.g. a
	//     cherry-pick through the escape hatch; indistinguishable from a review
	//     bypass). Reachability — NOT object existence — is the property that
	//     means "landed" (git show passes for a reverted/orphaned commit). The
	//     check asserts reachability via git rev-list --branches (dir-1) and
	//     git rev-list --max-count=<window> HEAD (dir-2 anchor walk), both now
	//     agent-allowed read-only plumbing (the prior permission gap closed by
	//     43f511e). dir-1 is WARN (NEVER FAIL); dir-2 is INFO (advisory; NEVER
	//     FAIL/WARN). Greenfield (not a work tree, no ledger, no committed
	//     entries) is SKIP — fail-open-safe, exactly like head-progress #19.
	//     This is the SAFETY LAYER INFORMing (doctor reconciles + reports; the
	//     escape hatch is legitimate, this is visibility not refusal).
	fmt.Fprintln(out, "  closeout-reach:")
	crr := checkCloseoutReach(abs)
	fmt.Fprintln(out, "    "+crr.String())
	applyTier(crr.tier, &problems, &warns)

	// Check #25 — rewrite-parity structural-consistency audit. Independent
	// defense-in-depth scan for ```rewrite-parity contract blocks in durable
	// closeout/checkpoint artifacts (same surfaces as behavioral-closure).
	// Validates structural schema/enums only — the commit-gate (Stage 1) and
	// closeout transition (Stage 2) are the primary enforcement surfaces;
	// doctor catches contracts that landed via paths that bypassed those gates.
	// OPT-IN: artifacts without a ```rewrite-parity block contribute no finding
	// (the contract governs only explicitly-declared deletion/rewrite slices).
	fmt.Fprintln(out, "  rewrite-parity:")
	rpr := checkRewriteParity(abs)
	fmt.Fprintln(out, "    "+rpr.String())
	applyTier(rpr.tier, &problems, &warns)

	// Check #26 — private-redlines registry hygiene. APPLICABILITY-GATED: the
	// entire section is OMITTED (not SKIP-printed) when no user-level redlines
	// registry exists — zero footprint for non-adopters (no warning, no output,
	// no file). Mirrors the dev-stale-embed #15 conditional-section precedent.
	// When a registry IS present, checkPrivateRedlines runs four paste-safe
	// sub-checks (file security, tracked-despite-sensitive, loadability, binding
	// hygiene) emitting only opaque subject IDs, registry paths, generic reason
	// codes, and raw permission bits. The full-term surface is `redlines
	// guidance` alone (unchanged).
	if redlinesUserRegistryPresent() {
		fmt.Fprintln(out, "  redlines:")
		rrr := checkPrivateRedlines(abs)
		fmt.Fprintln(out, "    "+rrr.String())
		applyTier(rrr.tier, &problems, &warns)
	}

	// Check #27 — dead-grants (inter-layer permission-grant liveness; TrueAI
	// defect 1a). Lints the LIVE opencode.jsonc for per-agent permission.bash
	// grants that shell-guard hard-denies BEFORE OpenCode consults the per-agent
	// table, using the shared permconfig engine model (CommandGroups compiled
	// exactly as ALLOWED_PATTERNS + the evaluate() branch structure; NEVER the
	// under-approximating internal/execro classifier). Severity is the
	// OPERATOR-CONFIRMED O2 ACTION-KEYED mapping: a dead `allow` or `ask` grant
	// FAILs (an allow is a capability that does not exist; an ask is an
	// interaction promise that can never fire); dead `deny` grants are
	// non-failing INFO (redundant — the engine already denies); zero findings is
	// a quiet PASS. The update path WARNs on the same findings without blocking
	// (warnIfDeadGrants), so repair stays available; this check is the
	// enforcing surface. Additive-only placement: the fenced checkArmedSchema
	// body and its runDoctor block (#2) are untouched.
	fmt.Fprintln(out, "  dead-grants:")
	dgr := checkDeadGrants(abs)
	fmt.Fprintln(out, "    "+dgr.String())
	applyTier(dgr.tier, &problems, &warns)

	// Check #28 — cohort-links (installed-tree ES-module link integrity; O4
	// Slice 3, ratified §C + Decision 2/O3). Scans the LIVE installed
	// .opencode/ JS tree (scripts, plugins, overlays, adopter files — the
	// bytes the runtime actually loads, never staging bytes) with eslink and
	// tiers findings by the O3 boundary predicate against the ACTIVE platform
	// set, whose membership oracle is the staged render via the shared
	// prepareSeamStaging front-half (the same pipeline seamApply,
	// accept-platform, and checkManagedDrift re-render through — all sites
	// partition edges against the identical active set). The two roles are
	// strictly separate: live bytes are what gets scanned; the staged set
	// only decides edge severity. A FAIL here blocks release via the
	// doctor-HEALTHY gate G0c (scripts/release-tag.sh:642-644), NOT
	// release_gate.go; an adopter CI running doctor fails on a proven
	// platform-bound broken link in the installed tree — deliberate,
	// ratified §C (intended enforcement). --allow-broken-cohort on
	// update/install/accept-platform never suppresses this check.
	//
	// DOGFOOD NOISE (ratified no-suppression; 2026-11-13 vendor-noise
	// amendment "a+b+c"): this repo's own installed tree carries known
	// unknowns (update-op debt + compaction-primitives, plus vendored
	// third-party deps under .opencode/node_modules) — doctor here will WARN
	// permanently. Documented, never suppressed, and no expected count is
	// hardcoded; vendor-dir unknowns collapse to ONE aggregate line (count +
	// rider) while proven edges and non-vendor unknowns stay itemized.
	fmt.Fprintln(out, "  cohort-links:")
	clr := checkCohortLinks(abs)
	fmt.Fprintln(out, "    "+clr.String())
	applyTier(clr.tier, &problems, &warns)

	// Check #29 — output-cap-pack (detect-and-suggest for the overlay pack
	// that carries the model-keyed output-token cap). Existing installs and
	// `install --minimal` receive only the inert core shim, so a configured
	// model the pack would match falls back to the runtime's own output
	// allowance until the pack is selected by hand. The check DETECTS that
	// state and SUGGESTS the remedy; it enables nothing and never FAILs (the
	// SAFETY LAYER INFORMs). Read-only over the project and user-level
	// OpenCode configs; it prints provider ids and model ids only — never a
	// value from provider options. See doctor_output_cap_pack.go.
	fmt.Fprintln(out, "  output-cap-pack:")
	ocr := checkOutputCapPackHint(abs)
	fmt.Fprintln(out, "    "+ocr.String())
	applyTier(ocr.tier, &problems, &warns)

	// Pause advisory (the SAFETY LAYER INFORMs). One line when the
	// pause-on-new-work sentinel is present in the target, nothing when it is
	// absent, so the disengaged report is byte-identical to what it was
	// without this. It is not a check: it has no tier, is counted nowhere, and
	// neither the verdict nor the exit code depends on it. Human report only —
	// see pauseDoctorNote.
	if !doctorJSONFlag {
		if note := pauseDoctorNote(abs, time.Now()); note != "" {
			fmt.Fprintln(out, note)
		}
	}

	// --json emission: replace the human summary with the machine report. The
	// report carries each check's release-context class; unclassified names
	// fail coverage (synthetic FAIL + problem) so an unknown check cannot
	// silently escape wrapper-side release routing. Exit semantics match the
	// human path: problems>0 → errSilent (non-zero).
	if doctorJSONFlag {
		rep := buildDoctorJSONReport(capw.results, problems, warns)
		enc := json.NewEncoder(cmd.OutOrStdout())
		if err := enc.Encode(rep); err != nil {
			return fmt.Errorf("doctor --json encode: %w", err)
		}
		if rep.Problems > 0 {
			return errSilent{}
		}
		return nil
	}

	// Summary.
	fmt.Fprintf(out, "summary: %d problem(s), %d warning(s)\n", problems, warns)
	if problems > 0 {
		fmt.Fprintln(out, "result: UNHEALTHY — see details above; run `vh-agent-harness update` to repair drift.")
		return errSilent{}
	}
	fmt.Fprintln(out, "result: HEALTHY")
	return nil
}

func applyTier(tier string, problems, warns *int) {
	switch tier {
	case tierFail:
		*problems++
	case tierWarn:
		*warns++
	}
}

// pauseDoctorNote is the one informational line doctor prints when the
// pause-on-new-work sentinel is present in the install enclosing dir (its
// target; the process cwd when no --target was given). It reports the state,
// engaged_at, the age and the reason, and returns "" when the sentinel is
// absent.
//
// ADVISORY, in three ways that are each load-bearing:
//
//   - It is not a check. It has no tier, is not counted, and doctor's verdict
//     and exit code do not depend on it. A paused repo is not an unhealthy
//     repo. When the install cannot even be located (a malformed run-shape.yml),
//     the line says the state could not be determined rather than guessing.
//   - It is human output only. The --json envelope is a per-check report with
//     a closed release-context routing (doctorReleaseRouting, pinned against
//     the emitted names by doctor_json_test.go), and the pause is not a check
//     of the tree; nothing is printed for it there, in either state.
//   - It cannot be mistaken for a result line. doctorLineCapture records a
//     line as a check when it starts with four spaces and its second field is
//     a tier token; this line starts with "note:", and every sentinel-provided
//     part of it has been through pauseSanitizeText, so no reason can give it
//     a second line or a different shape.
//
// The sentinel is resolved and read through the same helpers
// `pause-new-work status` uses, for the same directory, so the two cannot
// disagree — including outside any install, where both are silent.
func pauseDoctorNote(dir string, now time.Time) string {
	const advisory = "(informational only; it never changes this verdict)"
	const details = "Details: vh-agent-harness pause-new-work status"
	n, present, err := pauseNoticeFor(dir)
	switch {
	case err != nil:
		return "note: pause-new-work state could not be determined (" +
			pauseSanitizeText(err.Error()) + ") " + advisory + ". " + details
	case !present:
		return ""
	}
	var b strings.Builder
	b.WriteString("note: pause-new-work is engaged ")
	b.WriteString(advisory)
	b.WriteString(": ")
	if n.degraded {
		why := n.readErr
		if why == "" {
			why = "read error not available"
		}
		b.WriteString("degraded — the sentinel could not be read cleanly, so covered new work is refused as a precaution (" +
			why + "); engaged_at and reason unavailable")
	} else {
		n = n.withAge(now)
		switch {
		case n.since == "":
			b.WriteString("engaged_at not recorded")
		case n.age != "":
			b.WriteString("since " + n.since + ", age " + n.age)
		default:
			b.WriteString("since " + n.since + ", age unknown (" + n.ageWhy + ")")
		}
		if n.reason != "" {
			b.WriteString("; reason: " + n.reason)
		} else {
			b.WriteString("; no reason recorded")
		}
	}
	b.WriteString(". " + details)
	return b.String()
}

// checkSkillValidity is the 10th doctor check (Slice 1). It validates the
// frontmatter of every rendered skill under <target>/.opencode/skills/ using the
// Go-native schema.ValidateSkillFrontmatter (no python/JS shell-out). A skill
// whose SKILL.md is missing or has invalid frontmatter is a FAIL — a broken
// skill definition breaks opencode's skill discovery. No skills directory at all
// is SKIP (core-only or not-yet-installed). This makes skill health a first-class
// doctor signal alongside managed-drift and armed-schema.
//
// DIRECTORY ENUMERATION: this check derives its skill set INDEPENDENTLY via
// renderedSkillDirNames (every directory under .opencode/skills/), NOT via
// renderedSkillNames. renderedSkillNames filters a directory OUT when its
// SKILL.md is absent (it backs `skill list`'s RENDERED column and
// `validateSkills`, which must stay unchanged); reusing it here would make a
// half-deleted skill (directory present, SKILL.md deleted) silently invisible to
// the health gate, contradicting the "missing SKILL.md is a FAIL" contract above.
// Enumerating directories directly and treating os.IsNotExist on SKILL.md as a
// FAIL closes that gap without touching `skill list`.
func checkSkillValidity(target string) checkResult {
	const name = "skills"
	names := renderedSkillDirNames(target)
	if len(names) == 0 {
		return checkResult{name: name, tier: tierSkip,
			detail: "no rendered skills under .opencode/skills/ (core-only or not installed)"}
	}
	sort.Strings(names)
	var fails []string
	for _, n := range names {
		content, err := os.ReadFile(filepath.Join(target, ".opencode", "skills", n, "SKILL.md"))
		if err != nil {
			// A skill directory with no SKILL.md is a half-deleted skill: FAIL
			// (reuse the unreadable formatting for the non-NotExist case).
			if os.IsNotExist(err) {
				fails = append(fails, fmt.Sprintf("%s: SKILL.md missing", n))
			} else {
				fails = append(fails, fmt.Sprintf("%s: SKILL.md unreadable: %v", n, err))
			}
			continue
		}
		if verr := schema.ValidateSkillFrontmatter(content, n); verr != nil {
			fails = append(fails, fmt.Sprintf("%s: %s", n, oneLine(verr.Error())))
		}
	}
	if len(fails) > 0 {
		return checkResult{name: name, tier: tierFail,
			detail: fmt.Sprintf("%d of %d skill(s) invalid: %s", len(fails), len(names), strings.Join(fails, "; "))}
	}
	return checkResult{name: name, tier: tierPass,
		detail: fmt.Sprintf("%d rendered skill(s) valid", len(names))}
}

// requiredSubagentDepth is the minimum OpenCode `subagent_depth` this harness's
// delegation model needs to function. OpenCode's `subagent_depth` config caps
// how deeply a primary agent may nest subagents and defaults to 1 — at depth 1
// a primary can launch ONE subagent, but that subagent cannot launch another,
// which breaks every multi-level delegation path this harness relies on.
//
// The value is derived from the DEEPEST realistic delegation chain documented
// in AGENTS.md ("OpenCode operating model") plus the solution-brief command
// (`.opencode/commands/solution-brief.md`, which `agent: build` chains as
// `researcher -> debate -> planner`):
//
//	coordination -> researcher -> debate -> planner -> build -> committer
//
// Counting every delegation edge in that end-to-end path (coordination spawns
// the read-only researchers/debaters/planners, build runs the implementation,
// build delegates the git mutation to committer) yields 6 levels. The shorter
// everyday chain coordination -> build -> committer needs only 3, but doctor
// checks harness-READINESS (not current usage), so the threshold must cover the
// deepest documented chain the operator might invoke at any time. An operator
// who sets `subagent_depth: 10` (the documented workaround) passes with 4
// levels of headroom; a fresh checkout (default 1) or a too-low value is WARNed
// — not FAILed — so doctor stays HEALTHY on a brand-new clone and merely nudges
// the operator toward the documented fix.
const requiredSubagentDepth = 6

// parseOpencodeConfigDoc parses an opencode config body (opencode.json or
// opencode.jsonc) into a generic map. It tries strict JSON FIRST (the common
// shape for rendered opencode configs, which carry no comments) and only falls
// back to the canonical string-aware JSONC normalizer (internal/jsonc.Normalize)
// when strict parsing fails.
//
// The strict-first path is an optimization for the common strict-JSON opencode
// config (the real harness opencode.jsonc is strict JSON with no comments); it
// skips normalization entirely on the happy path. The string-aware fallback
// handles genuinely-JSONC opencode configs that carry real // line comments,
// /* */ block comments, or trailing commas — WITHOUT corrupting string literals
// such as the standard "$schema": "https://opencode.ai/config.json" URL (the
// `//` inside the URL is preserved, not stripped as a line comment). Returns the
// parsed doc and true on success, nil and false on failure (the caller decides
// SKIP-vs-continue per its contract).
func parseOpencodeConfigDoc(raw []byte) (map[string]any, bool) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err == nil {
		return doc, true
	}
	cleaned := jsonc.Normalize(raw)
	if err := json.Unmarshal(cleaned, &doc); err == nil {
		return doc, true
	}
	return nil, false
}

// checkSubagentDepth is the 11th doctor check. It validates that the EFFECTIVE
// merged OpenCode `subagent_depth` is sufficient for this harness's multi-level
// delegation model (see requiredSubagentDepth). OpenCode precedence is
// global/user -> project (project overrides global), so the check reads the
// PROJECT config first and falls back to USER/GLOBAL configs only when the
// project file is absent or lacks the key — this is the critical correctness
// property: a user-level override (the operator's documented workaround) is
// HONORED and never false-flagged as missing/wrong.
//
// CONFIG SOURCES by level (each level's files listed in OpenCode merge order —
// .json first, then .jsonc, so a later-merge-wins walk within the level yields
// the .jsonc value when both carry the key):
//   - project:   <target>/opencode.json, <target>/opencode.jsonc
//     (the repo-root opencode.jsonc is this harness's managed project file)
//   - global:    <userConfigDir>/opencode/opencode.json,
//     <userConfigDir>/opencode/opencode.jsonc   ($XDG_CONFIG_HOME or ~/.config)
//   - home-root: <userHomeDir>/.opencode.json   (single-file alternate global location)
//
// RESOLUTION MODEL: config files are grouped into PRECEDENCE LEVELS (project >
// global > home-root). The FIRST level that contributes a top-level
// `subagent_depth` wins; lower levels are reached only when every higher level
// lacks the key. WITHIN a level, OpenCode merges the files it accepts with
// later-merge-wins (config.json -> opencode.json -> opencode.jsonc), so when a
// level's .json AND .jsonc BOTH carry the key the .jsonc value is effective
// (not the .json value). This within-level .jsonc-beats-.json rule is the F1
// fix; the cross-level project > global > home-root order matches OpenCode
// (project files are read after global, so project wins) and is unchanged.
//
// User/global resolution mirrors checkAutoGateConfig: os.UserConfigDir() returns
// $XDG_CONFIG_HOME (if non-empty) else $HOME/.config on Unix. All candidates go
// through parseOpencodeConfigDoc (strict-JSON first, then a string-aware JSONC
// strip so the standard "$schema": "https://opencode.ai/config.json" URL is not
// corrupted), so a pure-JSON file is handled identically. `subagent_depth` is
// read as a TOP-LEVEL number.
//
// TIERING (WARN, never FAIL — see requiredSubagentDepth rationale):
//   - effective >= requiredSubagentDepth -> PASS, naming the effective value +
//     which source (project/user) contributed it.
//   - effective is the OpenCode default 1 (key absent everywhere) OR effective <
//     requiredSubagentDepth -> WARN with the required depth + the exact key/file
//     to set. WARN-not-FAIL mirrors checkConfigRefs's empty-model WARN: this is
//     an opt-in environment concern, and FAIL would mark every fresh checkout
//     UNHEALTHY.
//   - project opencode.jsonc present but UNPARSEABLE -> SKIP (config-refs and
//     managed-drift already own that surface; do not double-report). An ABSENT
//     project file is NOT a skip — the check keeps walking user/global candidates
//     so a user-level override still resolves.
//   - a present file carrying `subagent_depth` of the wrong type (not a number)
//     -> WARN naming the file + field.
//
// The check is READ-ONLY: it never mutates a config file and never shells out.
func checkSubagentDepth(target string) checkResult {
	const name = "subagent-depth"

	// 1. Build the precedence LEVELS (project > global > home-root). Each level
	//    lists its files in OpenCode's merge order — .json FIRST, .jsonc LAST —
	//    so a later-merge-wins walk within the level yields the .jsonc value
	//    when both carry the key (the F1 fix: within a level .jsonc beats .json).
	//    isProjectJSONC marks the repo-root opencode.jsonc so an unparseable
	//    instance SKIPs (config-refs/managed-drift own that surface) instead of
	//    being silently skipped-and-continued like a broken user file.
	type sdFile struct {
		label          string // human-readable, names the path
		path           string
		isProjectJSONC bool
	}
	type sdLevel struct {
		files []sdFile
	}
	var levels []sdLevel
	levels = append(levels, sdLevel{
		files: []sdFile{
			{label: "project opencode.json", path: filepath.Join(target, "opencode.json")},
			{label: "project opencode.jsonc", path: filepath.Join(target, "opencode.jsonc"), isProjectJSONC: true},
		},
	})
	if userDir, err := os.UserConfigDir(); err == nil {
		gDir := filepath.Join(userDir, "opencode")
		levels = append(levels, sdLevel{
			files: []sdFile{
				{label: fmt.Sprintf("user config (%s)", filepath.Join(gDir, "opencode.json")), path: filepath.Join(gDir, "opencode.json")},
				{label: fmt.Sprintf("user config (%s)", filepath.Join(gDir, "opencode.jsonc")), path: filepath.Join(gDir, "opencode.jsonc")},
			},
		})
	}
	if home, err := os.UserHomeDir(); err == nil {
		hFile := filepath.Join(home, ".opencode.json")
		levels = append(levels, sdLevel{
			files: []sdFile{
				{label: fmt.Sprintf("user config (%s)", hFile), path: hFile},
			},
		})
	}

	// 2. Walk levels in precedence order. For each level, merge its files per
	//    OpenCode's later-merge-wins (.jsonc beats .json) and capture the LAST
	//    file in merge order that carries a top-level `subagent_depth`. The
	//    FIRST level that contributes the key wins; a lower level is reached
	//    only when every higher level lacks it.
	for _, lvl := range levels {
		var haveKey bool
		var value any
		var source sdFile
		anyPresent := false
		for _, f := range lvl.files {
			raw, rerr := os.ReadFile(f.path)
			if rerr != nil {
				continue // absent file at this level — does not contribute
			}
			anyPresent = true
			doc, parsed := parseOpencodeConfigDoc(raw)
			if !parsed {
				if f.isProjectJSONC {
					// The repo-root managed file is owned by config-refs +
					// managed-drift; surface SKIP rather than double-reporting a
					// content problem this check does not own.
					return checkResult{name: name, tier: tierSkip,
						detail: "project opencode.jsonc unparseable (config-refs/managed-drift own that surface)"}
				}
				// An unparseable non-project file is ignored by OpenCode too, so
				// it cannot contribute an effective value — keep walking this
				// level's remaining files.
				continue
			}
			if v, ok := doc["subagent_depth"]; ok {
				// Later merge wins: overwrite with each successive file that has
				// the key, so a level's .jsonc beats its .json.
				haveKey = true
				value = v
				source = f
			}
		}
		if !anyPresent || !haveKey {
			continue // level absent or key not contributed here — fall through
		}
		// Effective value resolved from this level; source names the winning file.
		n, isNum := value.(float64)
		if !isNum {
			return checkResult{name: name, tier: tierWarn,
				detail: fmt.Sprintf(
					"subagent_depth in %s is %s (want number); set a whole number >= %d (e.g. \"subagent_depth\": %d)",
					source.label, jsonTypeName(value), requiredSubagentDepth, requiredSubagentDepth)}
		}
		if n >= float64(requiredSubagentDepth) {
			return checkResult{name: name, tier: tierPass,
				detail: fmt.Sprintf(
					"effective subagent_depth=%v from %s; sufficient for this harness's delegation model (>= %d)",
					numberDisplay(value), source.label, requiredSubagentDepth)}
		}
		return checkResult{name: name, tier: tierWarn,
			detail: fmt.Sprintf(
				"effective subagent_depth=%v from %s is below %d — this harness needs >= %d nesting levels for multi-level delegation (coordination→build→committer; the solution-brief chain coordination→researcher→debate→planner→build→committer); set \"subagent_depth\": %d (or higher) in your opencode config",
				numberDisplay(value), source.label, requiredSubagentDepth, requiredSubagentDepth, requiredSubagentDepth)}
	}

	// 3. Nothing set anywhere — effective is the OpenCode default 1.
	return checkResult{name: name, tier: tierWarn,
		detail: fmt.Sprintf(
			"subagent_depth not set in any opencode config; OpenCode defaults to 1, which breaks this harness's multi-level delegation (needs >= %d) — set \"subagent_depth\": %d in your opencode config",
			requiredSubagentDepth, requiredSubagentDepth)}
}

// checkSeamLineage reads the S1 lineage record. Absent => WARN (not seam-
// installed yet); unparseable or authority-leaked => FAIL; present => PASS.
func checkSeamLineage(target string) checkResult {
	lin, err := lineage.Read(target)
	if err != nil {
		return checkResult{name: "lineage", tier: tierFail,
			detail: fmt.Sprintf("lineage unreadable: %v (see .vh-agent-harness/lineage.yml)", err)}
	}
	if lin == nil {
		return checkResult{name: "lineage", tier: tierWarn,
			detail: "no lineage record (not seam-installed); run `vh-agent-harness install`"}
	}
	ref := lin.Template.Ref
	if ref == "" {
		ref = "(unset)"
	}
	return checkResult{name: "lineage", tier: tierPass,
		detail: fmt.Sprintf("rendered_by=%q ref=%q digest=%s",
			lin.Render.RenderedBy, ref, truncDigest(lin.Answers.Digest))}
}

// checkArmedSchema lints every schema'd file the seam owns. Slice 2/5.2:
//
//  1. Every core platform_armed file (vh-harness-profile.yml,
//     complexity-policy.yml): validate the live instance (schema-invalid =>
//     FAIL); missing => WARN (re-seeded on update).
//  2. The other four schema'd authorities — run-shape.yml, repo-recon-data.yml,
//     forbidden-patterns.project.js, and complexity-dispositions.yml — when
//     present in the live tree (Slice 5.2 full-registry wiring). These are
//     project_owned / external_generated, so absence is NOT a warn; only a
//     present-but-invalid instance is a FAIL.
//
// This is the authoritative lint surface: update reconciles (armed files),
// doctor lints (all schema'd files). The reconcile path already re-derives the
// merge on apply; doctor is the integrity probe an operator runs between updates.
func checkArmedSchema(target string) checkResult {
	defaults, err := corpus.CoreOwnershipDefaults()
	if err != nil {
		return checkResult{name: "armed-schema", tier: tierFail,
			detail: fmt.Sprintf("core ownership: %v", err)}
	}
	var problems []string
	armedCount := 0
	for path, rule := range defaults {
		if rule.Class != ownership.ClassPlatformArmed {
			continue
		}
		armedCount++
		live := filepath.Join(target, filepath.FromSlash(path))
		raw, rerr := os.ReadFile(live)
		if rerr != nil {
			if os.IsNotExist(rerr) {
				// Missing armed file: WARN per-file, but keep scanning.
				problems = append(problems, fmt.Sprintf("%s: missing (will be re-seeded by `vh-agent-harness update`)", path))
				continue
			}
			problems = append(problems, fmt.Sprintf("%s: unreadable: %v", path, rerr))
			continue
		}
		sch, ok := schema.SchemaForPath(path)
		if !ok {
			// An armed path with no registered schema is a platform bug;
			// substrate.Apply would already have refused it. Report FAIL.
			problems = append(problems, fmt.Sprintf("%s: no registered schema (platform bug)", path))
			continue
		}
		if errs := sch.Validator.Validate(raw); len(errs) > 0 {
			problems = append(problems, fmt.Sprintf("%s: schema-invalid: %s", path, fieldErrs(errs)))
		}
	}

	// Slice 5.2: lint the other four schema'd authorities when present. These
	// are project_owned / external_generated, so absence is silent (not a warn);
	// only a present-but-invalid instance is a FAIL. repo-recon-data.yml is
	// seeded blank on install (external_generated), so it is usually present and
	// valid; run-shape.yml and forbidden-patterns.project.js are optional;
	// complexity-dispositions.yml is seeded blank (project_owned).
	for _, sp := range additionalSchemaPaths() {
		live := filepath.Join(target, filepath.FromSlash(sp.path))
		raw, rerr := os.ReadFile(live)
		if rerr != nil {
			continue // absent is fine for these classes
		}
		if errs := sp.validator.Validate(raw); len(errs) > 0 {
			problems = append(problems, fmt.Sprintf("%s: schema-invalid: %s", sp.path, fieldErrs(errs)))
		}
	}

	if len(problems) == 0 {
		return checkResult{name: "armed-schema", tier: tierPass,
			detail: fmt.Sprintf("%d armed file(s) schema-conformant (+ additional schema'd authorities clean)", armedCount)}
	}
	// Distinguish pure-missing (all WARN) from schema-invalid/bug (FAIL).
	allMissing := true
	for _, p := range problems {
		if !strings.Contains(p, "missing") {
			allMissing = false
			break
		}
	}
	tier := tierFail
	if allMissing {
		tier = tierWarn
	}
	return checkResult{name: "armed-schema", tier: tier,
		detail: strings.Join(problems, "; ")}
}

// schemaPath is one additional (non-core-platform_armed) schema'd authority
// doctor lints when present.
type schemaPath struct {
	path      string
	validator schema.Validator
}

// checkDeadGrants is the 27th doctor check (TrueAI defect 1a, PR A): the
// inter-layer permission-grant liveness lint over the LIVE opencode.jsonc. A
// dead grant is a permission.bash entry whose configured action can never take
// effect because shell-guard (the engine hook) hard-denies every command the
// pattern matches BEFORE OpenCode consults the per-agent permission table —
// engine-over-table precedence is intentional defense-in-depth and is not
// changed; this check surfaces the grants that precedence dead-letters.
//
// Comparison source is the shared permconfig model (internal/permconfig):
// CommandGroups compiled exactly as the engine compiles ALLOWED_PATTERNS plus
// the evaluate() branch structure, honoring the card's modeling caveats —
// ordinary vh-agent-harness self-forms are reachable except git/gate-wrapper
// forms; git verbs outside git_readonly are table-rescuable (engine ask);
// forbidden-pattern/RF-B structural denies are out of scope.
//
// Severity is the OPERATOR-CONFIRMED O2 ACTION-KEYED mapping (2026-08-28):
//   - dead allow OR dead ask grant  -> FAIL (nonzero, G0c-blocking)
//   - only dead deny grants         -> INFO (redundant, non-failing)
//   - zero findings                 -> quiet PASS
//
// Missing opencode.jsonc is SKIP (managed-drift owns reporting the absence —
// mirrors checkOverlayPermissionState). A present-but-unparseable config is a
// FAIL: the emitter's output is always parseable, so this means corruption.
// The FAIL/WARN wording follows the operator-confirmed remediation-text
// contract (see permconfig.DeadGrantRemediation): it names ONLY remove /
// downgrade / route-through-vh-agent-harness-exec, never engine-allowlist
// addition via overlay, and attributes findings to the CONFIGURING table
// (agent + pattern + line), never to an actively-executing agent.
func checkDeadGrants(target string) checkResult {
	const name = "dead-grants"
	data, err := os.ReadFile(filepath.Join(target, "opencode.jsonc"))
	if err != nil {
		if os.IsNotExist(err) {
			return checkResult{name: name, tier: tierSkip,
				detail: "no opencode.jsonc (managed-drift reports absence)"}
		}
		return checkResult{name: name, tier: tierFail,
			detail: fmt.Sprintf("read opencode.jsonc: %v", err)}
	}
	findings, lintErr := permconfig.LintDeadGrantsInConfig(data)
	if lintErr != nil {
		return checkResult{name: name, tier: tierFail, detail: lintErr.Error()}
	}

	var actable, redundant []permconfig.DeadGrantFinding
	for _, f := range findings {
		if f.EntryValue == string(permconfig.Allow) || f.EntryValue == string(permconfig.Ask) {
			actable = append(actable, f)
		} else {
			redundant = append(redundant, f)
		}
	}

	if len(actable) > 0 {
		var parts []string
		for _, f := range actable {
			if f.SourceLine > 0 {
				parts = append(parts, fmt.Sprintf("%s (opencode.jsonc:%d)", f, f.SourceLine))
			} else {
				parts = append(parts, f.String())
			}
		}
		detail := fmt.Sprintf("dead allow/ask grant(s): %s. %s.", strings.Join(parts, "; "), permconfig.DeadGrantRemediation)
		if len(redundant) > 0 {
			detail += fmt.Sprintf(" (%d additional redundant dead deny grant(s) reported as INFO once these are repaired) Grants denied only by project-owned forbidden-pattern rules are out of scope and not counted here.", len(redundant))
		}
		return checkResult{name: name, tier: tierFail, detail: detail}
	}
	if len(redundant) > 0 {
		var parts []string
		for _, f := range redundant {
			parts = append(parts, f.String())
		}
		return checkResult{name: name, tier: tierInfo,
			detail: fmt.Sprintf("redundant deny grant(s) — the engine already denies these commands before the table is consulted, so the deny entry never fires: %s. Remove them for clarity if desired. Grants denied only by project-owned forbidden-pattern rules are out of scope and not counted here.", strings.Join(parts, "; "))}
	}
	return checkResult{name: name, tier: tierPass,
		detail: "no dead-lettered permission grants (every per-agent grant is engine-reachable or table-rescuable)"}
}

// checkCohortLinks is doctor check #28 (O4 Slice 3, ratified §C): installed-tree
// ES-module link integrity via eslink + the O3 boundary predicate.
//
// SCAN INPUT = LIVE INSTALLED bytes: the whole .opencode/ JS tree
// (sweepLiveCohortTree — scripts, plugins, overlays, adopter files), never
// staging bytes. MEMBERSHIP ORACLE = STAGED RENDER: the same shared
// prepareSeamStaging front-half seamApply and accept-platform use, so the
// active set (ActivePlatformPaths: staged walk minus inactive-capability
// residue, keeping {platform_managed, overlay_extension}) agrees with the
// pre-write refusal gate byte-for-byte on the same inputs. The two roles stay
// strictly separate: live bytes are what gets scanned; the staged set only
// decides edge severity.
//
// Severity (O3, exact):
//   - FAIL: any PROVEN broken edge where EITHER endpoint (importer or
//     provider) is in the active platform set. The set INCLUDES
//     preserved/diverged platform paths — they would render, and divergence
//     is the FAIL side (the state-lib skew family is the case this check
//     exists for). Consumer-deleted platform paths remain members but cannot
//     endpoint a broken edge (the scanner's provider-presence precondition).
//   - WARN: proven broken edges with BOTH endpoints adopter-internal, and ALL
//     unknown findings (dynamic imports, unparseable/unsupported syntax —
//     U6: unknown never justifies FAIL).
//   - PASS: clean tree (0 broken, 0 unknown).
//   - SKIP: uninitialized directory (no .opencode/ tree). Any OTHER stat
//     error (EACCES, ELOOP, I/O) or a non-directory .opencode is an
//     inspection FAIL carrying the rider — never a silent SKIP of an
//     installed but unassessable tree.
//
// A FAIL blocks release via the doctor-HEALTHY gate G0c
// (scripts/release-tag.sh:642-644 — the release-tag ceremony, NOT
// release_gate.go) and fails any adopter CI that runs doctor on a proven
// platform-bound broken link: deliberate enforcement, ratified §C.
// --allow-broken-cohort never suppresses this check.
//
// Every FAIL and WARN detail carries the mandatory literal rider
// (cohortRider): link integrity only; behavior of preserved files is not
// verified. No semantic or behavior claims are made anywhere.
//
// Dogfood note (ratified no-suppression; 2026-11-13 vendor-noise amendment
// "a+b+c"): this repo's own installed tree carries known unknowns (update-op
// debt + compaction-primitives, plus the vendored third-party deps under
// .opencode/node_modules the frozen grammar cannot parse), so doctor here
// WARNs permanently — documented, never suppressed, no hardcoded expected
// counts. Vendor-dir unknown findings (any node_modules/ path segment)
// collapse to ONE aggregate line stating their count and carrying the rider
// (never pretended zero); proven edges and non-vendor unknowns stay itemized
// — REPORTING only, tiering and scan scope unchanged.
func checkCohortLinks(target string) checkResult {
	const name = "cohort-links"
	opPath := filepath.Join(target, ".opencode")
	fi, serr := os.Stat(opPath)
	if serr != nil {
		if os.IsNotExist(serr) {
			return checkResult{name: name, tier: tierSkip,
				detail: "no .opencode/ tree (uninitialized directory; nothing to link-check)"}
		}
		// A stat error other than absence (EACCES, ELOOP, I/O) on an
		// INSTALLED tree is an inspection failure, not "uninitialized" —
		// fail loud; never silently skip an unassessable tree.
		return checkResult{name: name, tier: tierFail,
			detail: fmt.Sprintf("stat .opencode/: %v. Scope: %s", serr, cohortRider)}
	}
	if !fi.IsDir() {
		return checkResult{name: name, tier: tierFail,
			detail: fmt.Sprintf(".opencode exists but is not a directory; the installed JS tree cannot be scanned. Scope: %s", cohortRider)}
	}
	// Membership oracle: re-render staging through the shared seam front-half
	// (checkManagedDrift precedent). A render failure is a platform/template
	// bug, not an adopter finding — FAIL, exactly like managed-drift.
	ps, cleanup, err := prepareSeamStaging(target, installRenderAnswers(target), nil)
	if err != nil {
		return checkResult{name: name, tier: tierFail,
			detail: fmt.Sprintf("render staging for membership oracle: %v. Scope: %s", err, cohortRider)}
	}
	defer cleanup()

	tree, err := sweepLiveCohortTree(target)
	if err != nil {
		return checkResult{name: name, tier: tierFail,
			detail: fmt.Sprintf("%s. Scope: %s", err.Error(), cohortRider)}
	}
	c := scanCohortTree(tree, ActivePlatformPaths(ps.staging, ps.inactiveLive, ps.cls))

	if len(c.Refuse) > 0 {
		parts := make([]string, 0, len(c.Refuse))
		for _, e := range c.Refuse {
			parts = append(parts, fmt.Sprintf("%s imports %q from %s (missing symbol %s: %s)",
				e.Importer, e.Specifier, e.Provider, e.Symbol, oneLine(e.Reason)))
		}
		return checkResult{name: name, tier: tierFail,
			detail: fmt.Sprintf("%d proven broken link(s) touching the active platform set (importer or provider currently renders; %d module(s) scanned): %s. Repair one path at a time (accept-platform <path> --allow-broken-cohort) or fix the importer; --allow-broken-cohort never suppresses this check. Scope: %s",
				len(c.Refuse), c.Scanned, strings.Join(parts, "; "), cohortRider)}
	}
	if c.HasWarnSide() {
		itemizedUnknown, vendorUnknown := splitCohortUnknowns(c.Unknown)
		parts := make([]string, 0, len(c.Warn)+len(itemizedUnknown)+1)
		for _, e := range c.Warn {
			parts = append(parts, fmt.Sprintf("%s imports %q from %s (missing symbol %s: %s)",
				e.Importer, e.Specifier, e.Provider, e.Symbol, oneLine(e.Reason)))
		}
		for _, u := range itemizedUnknown {
			parts = append(parts, fmt.Sprintf("%s %q: %s", u.Path, u.Specifier, oneLine(u.Reason)))
		}
		if len(vendorUnknown) > 0 {
			// 2026-11-13 vendor-noise amendment (posture (c)): vendor
			// unknowns collapse to ONE aggregate clause (count + rider). The
			// summary total above still counts them — stated, never pretended
			// zero. Proven edges (listed before this clause) are NEVER
			// aggregated, wherever they sit.
			parts = append(parts, fmt.Sprintf(cohortVendorAggregateFmt, len(vendorUnknown), cohortRider))
		}
		return checkResult{name: name, tier: tierWarn,
			detail: fmt.Sprintf("%d adopter-internal proven broken link(s), %d unknown finding(s) (unknown findings are never a failure basis — U6; %d module(s) scanned): %s. Scope: %s",
				len(c.Warn), len(c.Unknown), c.Scanned, strings.Join(parts, "; "), cohortRider)}
	}
	return checkResult{name: name, tier: tierPass,
		detail: fmt.Sprintf("%d module(s) scanned, 0 broken link(s), 0 unknown finding(s)", c.Scanned)}
}

// additionalSchemaPaths lists the non-core-platform_armed schema'd authorities
// doctor lints if present (Slice 5.2). run-shape.yml is the S4 runtime shape
// (project_owned, .vh-agent-harness/); repo-recon-data.yml is the
// external_generated recon map; forbidden-patterns.project.js is the
// project_owned deny-rule payload; complexity-dispositions.yml is the
// project_owned disposition manifest. Each resolves to its registered validator.
func additionalSchemaPaths() []schemaPath {
	out := make([]schemaPath, 0, 4)
	for _, p := range []string{
		".vh-agent-harness/run-shape.yml",
		".opencode/repo-configs/repo-recon-data.yml",
		".opencode/repo-configs/forbidden-patterns.project.js",
		".opencode/repo-configs/complexity-dispositions.yml",
	} {
		if sch, ok := schema.SchemaForPath(p); ok {
			out = append(out, schemaPath{path: p, validator: sch.Validator})
		}
	}
	return out
}

// checkManagedDrift re-renders the core corpus into an out-of-tree staging dir
// and byte-compares every platform_managed path against the live tree. Drift or
// absence => FAIL (run `vh-agent-harness update`). It exercises the renderer + classifier
// the seam uses, so a doctor pass is a faithful integrity probe.
//
// Ownership-override-aware (decision A2, narrowed by the F3 fix / P1-DRIFT-002):
// the byte-compare filter gates on the EFFECTIVE ownership ORIGIN, not merely
// the effective class. ownership.Resolve reconciles platform defaults with the
// project's raise-only harness-ownership.yml overrides, and each EffectiveEntry
// records how its class was derived. Only a path whose effective class was
// GENUINELY RAISED above its platform default by an override
// (EffectiveEntry.Origin == OriginOverrideRaise) is treated as preserved — NOT
// every path whose effective class differs from platform_managed. update
// (substrate.Apply) already routes a raised path to ActionProjectPreserved, so
// its live bytes are intentionally divergent; doctor surfaces such a present-
// and-divergent raised path as a non-failing `preserved` (tierInfo) signal
// instead of a perpetual FAIL — closing the gap where doctor re-rendered,
// byte-compared, and failed forever on a divergence the update it points at is a
// no-op-by-design on. Default-class non-managed files (project_owned seeds like
// README.md/Makefile, the platform_armed profile, external_generated recon data)
// diverge by design and are silently skipped — they are NOT overrides.
//
// An absent override file (the common case) resolves to nil overrides, so every
// path keeps OriginDefault and behavior is byte-identical to the raw-class check
// for repos without overrides.
func checkManagedDrift(target string) checkResult {
	return checkManagedDriftWithRoster(target, nil)
}

// checkManagedDriftWithRoster is checkManagedDrift with an optional out-parameter
// for the review-roster state of the re-render: when rs is non-nil it receives
// the compiled roster (nil when the compiler is not selected for this render)
// or the render error, so the caller can classify a drifted compiled artifact
// (doctor_roster.go). With rs == nil the result is byte-identical to
// checkManagedDrift. The managed-drift tier never depends on rs: a drifted
// compiled roster is real drift and FAILs the same way it always did; the
// roster state only ADDS a provenance explanation to an existing FAIL.
func checkManagedDriftWithRoster(target string, rs *managedDriftRoster) checkResult {
	// First render with the shared pipeline so we obtain the request-scoped
	// inactive-live-path set (capability-owned core outputs NOT in the resolved
	// selection). The active ownership map EXCLUDES those paths, so prior-version
	// files left over from a selected→deselected transition are NOT counted as
	// drift (they are inactive residue, exempt by exact path).
	sub, err := coreSubFSImpl()
	if err != nil {
		return checkResult{name: "managed-drift", tier: tierFail, detail: err.Error()}
	}
	staging, err := os.MkdirTemp("", "harness-doctor-staging-*")
	if err != nil {
		return checkResult{name: "managed-drift", tier: tierFail,
			detail: fmt.Sprintf("create staging: %v", err)}
	}
	defer os.RemoveAll(staging)
	r := substrate.EmbedFSRenderer{Source: sub}
	// Render with the SAME pipeline seamApply uses (core + active overlays + live
	// S3 profile answers), so the doctor re-render is faithful to the operator's
	// feature/overlay decisions AND the install-identity answers
	// (project_name/slug/coordinator_dir recovered from lineage). Without the
	// profile answers a features.backlog=true project would false-flag drift on
	// opencode.jsonc (the conditional would collapse); without the recovered
	// install answers the token-bearing managed files would false-flag drift
	// whenever the install name/slug differ from the target dir basename.
	answers := mergeRenderAnswers(installRenderAnswers(target), readProfileAnswers(target))
	// defaults is the ONE ownership map of this re-render (seamOwnershipDefaults,
	// assembled inside the render): the selection-aware core walk — inactive
	// capability-owned paths already excluded — an overlay_extension rule for
	// every path the active overlays contributed, and the generated body-only
	// leaf prompt exactly when this render stages it. The overrides below are
	// resolved against THAT map — the same one `update` resolves them against
	// — never against a map assembled here, so doctor and update cannot
	// disagree about whether an override names a known path.
	var defaults ownership.ModuleDefaults
	if _, _, _, rc, d, err := renderSeamStagingWithRoster(staging, r, answers, target, nil); err != nil {
		if rs != nil {
			rs.err = err
		}
		return checkResult{name: "managed-drift", tier: tierFail,
			detail: fmt.Sprintf("render staging: %v", err)}
	} else {
		defaults = d
		if rs != nil {
			rs.roster = rc
		}
	}
	overrides, oerr := readOwnershipOverrides(target)
	if oerr != nil {
		return checkResult{name: "managed-drift", tier: tierFail,
			detail: fmt.Sprintf("read ownership overrides: %v", oerr)}
	}
	eff, rverr := ownership.Resolve(defaults, overrides)
	if rverr != nil {
		return checkResult{name: "managed-drift", tier: tierFail,
			detail: fmt.Sprintf("ownership resolve (raise-only): %v", rverr)}
	}
	// Origin-hash update sync: load the persisted origin-hash store so a
	// platform_managed file the consumer EDITED (live diverged from the
	// platform's last-recorded origin) OR DELETED (absent but previously
	// rendered) is recognized as a SANCTIONED preserved state (update
	// deliberately preserves/respects it via ActionManagedDiverged) rather than
	// reported as unresolvable drift/missing. Both decisions route through the
	// SHARED managedfile.ClassifyPreserved so doctor AGREES with Apply's
	// planOutcome (F1): the two call the same classifier and so never disagree
	// on preserved-vs-genuine. A read error / missing store is tolerated here:
	// doctor is diagnostic, and falling back to the raw live-vs-staged compare
	// (no carve-out) is fail-LOUD (reports drift/missing), never fail-silent —
	// the hard fail-closed contract lives in Apply, not here.
	originStore, _ := originhash.Read(target)
	// F3: doctor consults the SAME effective regenerated set Apply uses
	// (effectiveRegeneratedPaths) — not the bare declared set. opencode.jsonc is
	// DECLARED regenerated but EFFECTIVELY so only when a valid origin record
	// exists; pre-migration (nil store) it falls through to the three-way check.
	// Reading the set once here (after the tolerant origin read) keeps the two
	// consumer-preserved carve-out sites below in lock-step with Apply.
	effectiveRegen := effectiveRegeneratedPaths(regeneratedPlatformPaths, originStore)
	// Surface-at-friction (researches/decisions/2026-08-04-capability-discovery-
	// audit.md §6 entry 1): carry the drifted/missing PATHS (not just counts)
	// into the FAIL detail so the message is self-routing. A drift an operator
	// cannot programmatically distinguish from bit-rot gets BOTH remedies inline.
	// consumerPreservedEdit/Delete carry the sanctioned preserved-state PATHS
	// (consumer hand-edits / consumer deletions update respects) into the
	// non-failing INFO detail so the operator can find/re-baseline them — and
	// crucially the deletion signal does NOT carry the false "run update to
	// re-render missing files" claim (update will NOT restore a deletion it
	// respects; F1).
	drifted, missing, preserved := 0, 0, 0
	consumerPreservedEdit, consumerPreservedDelete := 0, 0
	consumerPreservedStale := 0
	migrationStalled := 0
	checked := 0
	var driftedPaths, missingPaths []string
	var consumerPreservedEditPaths, consumerPreservedDeletePaths []string
	var consumerPreservedStalePaths []string
	var migrationStalledPaths []string
	// First contact with a foreign FILE at the generated leaf prompt path: the
	// path is classified here only when this render stages a copy (a declared
	// seat), and a file the harness did not write there is one update REFUSES
	// outright before staging (foreignLeafPromptFileError). So neither the
	// generic "drifted — run update" FAIL nor the unknown-baseline "update
	// preserves it" line may be said of it; report the refusal itself, with
	// its remedies, under the same text update prints. Anything else at the
	// path (free, or ledgered) falls through to the ordinary comparison in
	// the loop. It runs for every class the staged path may carry: a regular
	// file without a ledger entry is refused unless the path is project_owned
	// — then the file is the adopter's by declaration, and the loop below
	// reports it preserved.
	//
	// A NON-regular entry at the path is NOT this pre-pass's case: that is
	// the loop's one rule for every managed path (it reads each live entry
	// through readLiveEntry, which inspects before anything opens, and FAILs
	// the entry by path and kind whatever the class), so the leaf prompt is
	// refused here only for what the harness can learn from a file's bytes
	// and the ledger.
	foreignLeafDetail := ""
	if entry, staged := eff[resolver.LeafPromptRelPath]; staged {
		if ferr := foreignLeafPromptFileError(target, entry.Class == ownership.ClassProjectOwned); ferr != nil {
			foreignLeafDetail = ferr.Error()
		}
	}
	leafForeign := foreignLeafDetail != ""
	// Managed paths whose live entry is not a regular file — a symbolic link,
	// a directory, a named pipe, a socket or a device — named by path and
	// kind for the FAIL below. Nothing was opened: readLiveEntry classifies
	// first, and an open on a named pipe blocks until a writer appears, which
	// is the hang this loop used to have (it read every default path's live
	// bytes before looking at what the path held).
	var nonRegularPaths []nonRegularLiveEntry
	for path := range defaults {
		if leafForeign && path == resolver.LeafPromptRelPath {
			// Counted like any managed path; reported by the refusal above.
			checked++
			continue
		}
		// Resolve seeds every default path, so eff[path] is always present; its
		// Origin records whether an override genuinely raised the class.
		entry := eff[path]
		raised := entry.Origin == ownership.OriginOverrideRaise
		managed := !raised && entry.Class == ownership.ClassPlatformManaged
		if !raised && !managed && path != resolver.LeafPromptRelPath {
			// Default (non-raised) non-managed class: project_owned seeds
			// (README.md, Makefile, backlog.md…), the platform_armed profile
			// (vh-harness-profile.yml), or external_generated recon data. These
			// legitimately diverge from a fresh render BY DESIGN (operator-curated
			// / armed-and-editable / externally built) and are NOT ownership
			// overrides, so they are silently skipped — never counted as drift or
			// preserved, and never read. This restores pre-A2 behavior for the
			// common no-override install (F3 fix: the preserved gate is "origin ==
			// override-raise", NOT "effective class != platform_managed").
			// (The leaf prompt is still visited so the one non-regular rule
			// covers it under every class; a regular entry there, under a class
			// that is neither managed nor raised, has nothing to compare.)
			continue
		}
		staged := readLiveEntry(staging, path)
		live := readLiveEntry(target, path)
		if live.state == liveEntryNotRegular {
			// ONE rule, every class the path may carry (managed, raised to
			// project_owned, or the leaf prompt): the entry is reported by
			// path and kind, never opened, and nothing is said about its
			// bytes — update refuses to write onto it or through it.
			nonRegularPaths = append(nonRegularPaths, nonRegularLiveEntry{path: path, kind: live.kind()})
			if managed {
				checked++
			}
			continue
		}
		if raised {
			// Genuinely RAISED above its platform default by an ownership override
			// (e.g. platform_managed -> project_owned). update (substrate.Apply)
			// routes such a path to ActionProjectPreserved, so the live bytes are
			// intentionally divergent. A present-and-divergent raised path is
			// surfaced as a non-failing `preserved` (tierInfo) signal instead of a
			// perpetual FAIL. Absence is silent: a raised path is the operator's
			// concern (update never seeds/touches it), so a missing raised file is
			// neither drift nor preservation.
			if staged.state == liveEntryRegular && live.state == liveEntryRegular && string(live.bytes) != string(staged.bytes) {
				preserved++
			}
			continue
		}
		if !managed {
			// The leaf prompt under a class that is neither managed nor
			// raised (see above): a regular entry with nothing to compare.
			continue
		}
		checked++
		if staged.state != liveEntryRegular {
			// A managed path that fails to render as a regular file is a
			// platform/template bug.
			drifted++
			driftedPaths = append(driftedPaths, path)
			continue
		}
		if live.state != liveEntryRegular {
			if live.state == liveEntryAbsent {
				// F1 — consumer-deletion reconciliation. Before counting an
				// absent managed path as missing drift, consult the SHARED
				// managedfile.ClassifyPreserved so doctor AGREES with Apply's
				// planOutcome (which routes this exact case to
				// ActionManagedDiverged "consumer-deleted; not re-seeded"). A
				// tracked (recorded origin) + non-regenerated path the consumer
				// DELETED is a sanctioned preserved state update RESPECTS — NOT
				// missing drift whose prescribed remedy ("run update to re-render
				// missing files") is a FALSE claim for this path (update will
				// NOT re-seed a deletion it respects). Route it to the non-failing
				// consumer-preserved-deletion signal. A path with NO recorded
				// origin (bootstrap / pre-feature) or a REGENERATED path stays
				// genuine missing (update will seed / overwrite it), so the FAIL
				// remedy stays accurate there.
				regenerated := effectiveRegen[path]
				origin, hadOrigin := "", false
				if originStore != nil {
					origin, hadOrigin = originStore.Lookup(path)
				}
				if reason := managedfile.ClassifyPreserved(regenerated, hadOrigin, origin,
					managedfile.LiveState{Absent: true}, ""); reason == managedfile.ConsumerDelete {
					consumerPreservedDelete++
					consumerPreservedDeletePaths = append(consumerPreservedDeletePaths, path)
					continue
				}
				missing++
				missingPaths = append(missingPaths, path)
			} else {
				// liveEntryUnreadable: the entry is a regular file (or one
				// os.Lstat itself could not inspect) that cannot be read
				// (permission, transient I/O). Route through the SHARED
				// ClassifyPreserved so doctor AGREES with Apply:
				// a no-origin unreadable file is UnknownBaseline (migration-
				// stalled, non-failing); a tracked unreadable file is Unreadable
				// (preserved, non-failing). Only a non-preserved case stays
				// drifted FAIL.
				regenerated := effectiveRegen[path]
				origin, hadOrigin := "", false
				if originStore != nil {
					origin, hadOrigin = originStore.Lookup(path)
				}
				reason := managedfile.ClassifyPreserved(regenerated, hadOrigin, origin,
					managedfile.LiveState{IsRegular: true, Readable: false}, "")
				if reason == managedfile.Unreadable {
					consumerPreservedEdit++
					consumerPreservedEditPaths = append(consumerPreservedEditPaths, path)
					continue
				}
				if reason == managedfile.UnknownBaseline {
					migrationStalled++
					migrationStalledPaths = append(migrationStalledPaths, path)
					continue
				}
				drifted++
				driftedPaths = append(driftedPaths, path)
			}
			continue
		}
		if string(live.bytes) != string(staged.bytes) {
			// Origin-hash carve-out (R3-B3 + F1 shared model). A platform_managed
			// file the consumer EDITED (live diverged from the recorded origin)
			// is a sanctioned preserved state — update deliberately preserves it
			// (ActionManagedDiverged) — so doctor surfaces it as non-failing
			// consumer-preserved, NOT a perpetual drifted FAIL whose prescribed
			// remedy (`update`) is a no-op for this path. The decision routes
			// through the SHARED managedfile.ClassifyPreserved (the same
			// classifier Apply's planOutcome calls) so doctor AGREES with update
			// rather than hand-rolling an origin comparison. A file whose live
			// hash MATCHES its origin (stale-but-unedited: platform moved on,
			// consumer did not) is genuine drift — update overwrites it, the FAIL
			// remedy is correct. A REGENERATED path is genuine drift (update
			// overwrites it; warnIfAllowedCommandsCustomized warns at update time)
			// — never preserved (R4-B1). F6: a file with no recorded origin but
			// EXISTING live bytes is UnknownBaseline (migration-stalled) — update
			// preserves it; doctor must surface it as non-failing too so the two
			// agree. We are inside the live!=staged branch, so live.Hash !=
			// stagedHash always holds here and the classifier's self-heal branch
			// (live==staged) never fires.
			regenerated := effectiveRegen[path]
			origin, hadOrigin := "", false
			if originStore != nil {
				origin, hadOrigin = originStore.Lookup(path)
			}
			liveState := managedfile.LiveState{IsRegular: true, Readable: true, Hash: originhash.Digest(live.bytes)}
			stagedDigest := originhash.Digest(staged.bytes)
			reason := managedfile.ClassifyPreserved(regenerated, hadOrigin, origin,
				liveState, stagedDigest)
			if reason == managedfile.ConsumerEdit {
				// Both-moved split (stale-preserve cohort skew). ConsumerEdit
				// already proves live != origin; when the CURRENT corpus digest
				// ALSO differs from the recorded origin, the platform moved on
				// while the consumer edit stands — the preserved file did not
				// receive the platform's newer bytes. That subset is surfaced as
				// preserved-stale-vs-corpus at WARN (distinct from the ordinary
				// consumer-preserved INFO, and NEVER a FAIL: the edit is still a
				// sanctioned preserved state — this is a reporting-escalation,
				// not a drift verdict). live != staged alone (staged == origin)
				// stays plain consumer-preserved: the platform merely re-rendered
				// the bytes the consumer's base was recorded from. An empty origin
				// entry is never stale (mirrors stalePreservedPaths' guard):
				// staleness must be PROVEN, and an unprovable baseline falls to
				// the ordinary preserved report.
				if origin != "" && stagedDigest != origin {
					consumerPreservedStale++
					consumerPreservedStalePaths = append(consumerPreservedStalePaths, path)
				} else {
					consumerPreservedEdit++
					consumerPreservedEditPaths = append(consumerPreservedEditPaths, path)
				}
				continue
			}
			if reason == managedfile.UnknownBaseline {
				migrationStalled++
				migrationStalledPaths = append(migrationStalledPaths, path)
				continue
			}
			drifted++
			driftedPaths = append(driftedPaths, path)
		} else {
			// live == staged (byte-identical to current corpus). Normally "in
			// sync" — but a no-origin file (F6) is still UnknownBaseline: Apply
			// stalls it, so doctor must surface it as migration-stalled to
			// agree. Consult ClassifyPreserved for the no-origin case only (the
			// hadOrigin + live==origin case is genuinely in sync and stays
			// silent; ClassifyPreserved returns "" for it).
			regenerated := effectiveRegen[path]
			origin, hadOrigin := "", false
			if originStore != nil {
				origin, hadOrigin = originStore.Lookup(path)
			}
			liveState := managedfile.LiveState{IsRegular: true, Readable: true, Hash: originhash.Digest(live.bytes)}
			if reason := managedfile.ClassifyPreserved(regenerated, hadOrigin, origin,
				liveState, originhash.Digest(staged.bytes)); reason == managedfile.UnknownBaseline {
				migrationStalled++
				migrationStalledPaths = append(migrationStalledPaths, path)
			}
			// else: genuinely in sync (hadOrigin and live matches origin/staged)
		}
	}
	switch {
	case drifted > 0, missing > 0, foreignLeafDetail != "", len(nonRegularPaths) > 0:
		// The drifted / missing counts keep their existing detail; a non-
		// regular entry and a foreign leaf prompt are appended as their own
		// clauses so an operator reading either surface sees the one
		// actionable text.
		detail := ""
		switch {
		case drifted > 0:
			detail = formatManagedDriftFail(
				fmt.Sprintf("%d drifted-vs-render, %d missing of %d managed", drifted, missing, checked),
				driftedPaths, missingPaths) + rosterDriftProvenance(target, staging, driftedPaths, rs)
		case missing > 0:
			detail = formatManagedDriftFail(
				fmt.Sprintf("%d missing of %d managed", missing, checked),
				driftedPaths, missingPaths)
		}
		if len(nonRegularPaths) > 0 {
			if detail != "" {
				detail += "; "
			}
			detail += formatNonRegularEntries(nonRegularPaths)
		}
		if foreignLeafDetail != "" {
			if detail != "" {
				detail += "; "
			}
			detail += foreignLeafDetail
		}
		return checkResult{name: "managed-drift", tier: tierFail, detail: detail}
	case consumerPreservedStale > 0 || consumerPreservedEdit > 0 || consumerPreservedDelete > 0 || preserved > 0 || migrationStalled > 0:
		// Non-failing: all checked managed files are either in sync OR in a
		// sanctioned preserved state. consumer-preserved-edit = consumer hand-
		// edits update preserves by origin-hash (NOT drift update would repair);
		// consumer-preserved-deletion = consumer deletions update respects
		// (NOT re-seeded — and NOT accompanied by the false "run update to
		// re-render missing files" claim, F1); preserved = override-raised out
		// of platform_managed; migration-stalled = existing files with no
		// recorded origin (F6 adoption-migration — update preserves, awaiting
		// baseline resolution). Name the consumer-preserved paths so the
		// operator can find/re-baseline them.
		//
		// preserved-stale-vs-corpus (the both-moved subset of consumer-preserved
		// edits: the current corpus digest differs from the recorded origin)
		// escalates the tier to WARN while keeping doctor HEALTHY (WARNs never
		// increment the problem count and never block G0c): the skew class
		// where a preserved file lags the corpus while its sibling docs/schema
		// advanced used to be indistinguishable-at-a-glance INFO. NEVER FAIL
		// for this class — the edit remains a sanctioned preserved state; the
		// WARN wording states the functional consequence only (the preserved
		// file did not receive the platform's changes; dependent runtime files
		// or documentation may no longer match it), never a specific-gate
		// claim the hashes cannot carry.
		parts := []string{fmt.Sprintf("%d managed file(s) in sync", checked)}
		if consumerPreservedStale > 0 {
			parts = append(parts, fmt.Sprintf("%d preserved-stale-vs-corpus (update preserved your edit, but the platform's version has since changed — the preserved file did NOT receive those platform changes; dependent runtime files or documentation may no longer match it)", consumerPreservedStale))
			parts = append(parts, capPathList("preserved-stale-vs-corpus", consumerPreservedStalePaths))
		}
		if consumerPreservedEdit > 0 {
			parts = append(parts, fmt.Sprintf("%d consumer-preserved edit(s) (origin-hash: update preserves your edit)", consumerPreservedEdit))
			parts = append(parts, capPathList("consumer-preserved-edit", consumerPreservedEditPaths))
		}
		if consumerPreservedDelete > 0 {
			parts = append(parts, fmt.Sprintf("%d consumer-preserved deletion(s) (origin-hash: update respects your deletion; not re-seeded)", consumerPreservedDelete))
			parts = append(parts, capPathList("consumer-preserved-deletion", consumerPreservedDeletePaths))
		}
		if migrationStalled > 0 {
			parts = append(parts, fmt.Sprintf("%d migration-stalled (F6: existing file, no origin record; update preserves, awaiting baseline resolution)", migrationStalled))
			parts = append(parts, capPathList("migration-stalled", migrationStalledPaths))
		}
		if preserved > 0 {
			parts = append(parts, fmt.Sprintf("%d project-preserved (ownership override)", preserved))
		}
		tier := tierInfo
		if consumerPreservedStale > 0 {
			tier = tierWarn
		}
		return checkResult{name: "managed-drift", tier: tier,
			detail: strings.Join(parts, "; ")}
	default:
		return checkResult{name: "managed-drift", tier: tierPass,
			detail: fmt.Sprintf("%d managed file(s) in sync", checked)}
	}
}

// driftRecoverySuffix is the self-routing remedy block appended to every
// managed-drift / drift FAIL detail. It surfaces BOTH remedies because the
// harness cannot programmatically distinguish bit-rot (fix = destructive
// `update`) from a deliberate local edit (fix = safeguard, then a
// durability route). This is the surface-at-friction principle
// (researches/decisions/2026-08-04-capability-discovery-audit.md §6 entry 1,
// the SIGNED OFF entry): a fail-closed result must name the sanctioned
// alternative inline so the operator routes without losing a deliberate edit.
//
// Origin-hash note: a platform_managed file the consumer has EDITED (live
// diverged from the recorded origin hash) is NOT in the drifted FAIL set —
// update PRESERVES it (ActionManagedDiverged) and doctor surfaces it as a
// non-failing consumer-preserved signal. So the drifted set here is genuine
// bit-rot / stale-but-unedited / bootstrap drift that `update` WILL overwrite:
// the DESTRUCTIVE claim is accurate for this set. A deliberate edit that ended
// up in this set (e.g. pre-origin-hash bootstrap, no recorded origin) should be
// safeguarded and routed to remedy (2) so it becomes durable rather than
// reverted.
//
// (1) DESTRUCTIVE: `update` re-renders drifted/missing files from the corpus,
// discarding local edits (this is the bit-rot fix and the incident-2026-08-06
// hazard when applied to a deliberate edit). (2) SAFEGUARD-FIRST, then route
// BY SHAPE (the corrected vocabulary from 89ea161 — the same-path overlay
// promotion this block taught until S4 is refuted: overlay packs are
// ADDITIVE-ONLY, and a pack unit at a path a builtin already renders fails
// closed with ErrShadowBuiltin, internal/overlay/shadow.go): an overlay pack
// fits NEW paths only; keeping a deliberate edit at an EXISTING rendered path
// requires raising that path to project_owned in harness-ownership.yml and
// taking on the per-release re-check + re-apply burden. The runbook docs key
// carries the full procedure.
const driftRecoverySuffix = " — remedies: (1) run `vh-agent-harness update` to re-render drifted/missing files from the corpus (DESTRUCTIVE: overwrites those files; consumer-edited managed files are preserved separately by origin-hash and are NOT in this set); (2) if a drift is a deliberate edit you must keep, SAFEGUARD it first (back up the live bytes; inspect with `vh-agent-harness diff`), then route by shape: an overlay pack (.vh-agent-harness/overlays/<pack>/) fits ADDITIONS only — a NEW unit path, because a pack cannot shadow a builtin at the same path (fail-closed) — while keeping the edit at an EXISTING rendered path requires raising that path to project_owned in .vh-agent-harness/harness-ownership.yml and re-checking platform deltas, re-applying your changes, each release. Runbook: `vh-agent-harness docs preserved-managed-reconciliation`."

// driftDetailPathCap is the maximum number of paths per category (drifted /
// missing) embedded inline in a FAIL detail. The detail renders as a single
// line in the doctor/preflight table, and the recovery commands are identical
// regardless of which specific path drifted, so capping keeps the line
// readable while still NAMING the paths (the load-bearing fix). A truncation
// note points at `vh-agent-harness diff` for the complete list.
const driftDetailPathCap = 10

// capPathList renders "<label>: <p1>, <p2>" for the (sorted) paths, capped at
// driftDetailPathCap with a "(and N more — run `vh-agent-harness diff` for the
// full list)" truncation note. Returns "" when paths is empty so callers can
// skip empty categories cleanly.
func capPathList(label string, paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	sort.Strings(paths)
	if len(paths) <= driftDetailPathCap {
		return label + ": " + strings.Join(paths, ", ")
	}
	return fmt.Sprintf("%s: %s (and %d more — run `vh-agent-harness diff` for the full list)",
		label, strings.Join(paths[:driftDetailPathCap], ", "), len(paths)-driftDetailPathCap)
}

// formatNonRegularEntries renders the managed-drift FAIL clause for managed
// paths whose live entry is not a regular file: each by path and kind (capped
// like the drifted/missing lists), then the ONE remedy for the entry and the
// route back to the platform bytes. Nothing was opened — readLiveEntry
// inspects first, because an open on a named pipe blocks until a writer
// appears — so nothing is said about bytes, and accept-platform is never
// offered as a way to deal with the entry (it refuses one too): removal by
// hand is the remedy. The entries are sorted by path (a copy is made; the
// caller's slice is left as it was).
func formatNonRegularEntries(entries []nonRegularLiveEntry) string {
	sorted := append([]nonRegularLiveEntry(nil), entries...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].path < sorted[j].path })
	items := make([]string, 0, len(sorted))
	for _, e := range sorted[:min(len(sorted), driftDetailPathCap)] {
		items = append(items, fmt.Sprintf("%s is %s, not a regular file", e.path, e.kind))
	}
	list := strings.Join(items, "; ")
	if rest := len(sorted) - driftDetailPathCap; rest > 0 {
		list += fmt.Sprintf(" (and %d more — run `vh-agent-harness diff` for the full list)", rest)
	}
	noun, verb, pronoun, remedy := "path holds", "it was not", "it", "Remove it by hand"
	if len(sorted) != 1 {
		noun, verb, pronoun, remedy = "paths hold", "none was", "them", "Remove each by hand"
	}
	return fmt.Sprintf("%d managed %s an entry that is not a regular file (%s); %s opened, read or compared, and `vh-agent-harness update` refuses to write onto or through %s: %s, then re-run `vh-agent-harness update` (where `update` keeps a removed path absent as a deletion, `vh-agent-harness accept-platform <path>` puts the platform bytes back)",
		len(sorted), noun, list, verb, pronoun, remedy)
}

// formatManagedDriftFail renders a managed-drift FAIL detail line that NAMES the
// drifted/missing paths (capped) and surfaces BOTH remedies via
// driftRecoverySuffix. Shared by checkManagedDrift (doctor + preflight seam
// path) and checkDrift (preflight legacy manifest path); summary carries the
// count header appropriate to each caller (e.g. "3 drifted, 1 missing of 50
// managed" or "2 drifted, 0 missing, 1 unexpected").
func formatManagedDriftFail(summary string, driftedPaths, missingPaths []string) string {
	var b strings.Builder
	b.WriteString(summary)
	if seg := capPathList("drifted-vs-render", driftedPaths); seg != "" {
		b.WriteString(" — ")
		b.WriteString(seg)
	}
	if seg := capPathList("missing", missingPaths); seg != "" {
		b.WriteString(" — ")
		b.WriteString(seg)
	}
	b.WriteString(driftRecoverySuffix)
	return b.String()
}

// overlayPermRecoveryCmd is the recovery command surfaced when the overlay-perm
// check detects unresolved permissions. Since O5 (P2-PIPELINE-001 Slice 2), the
// Go-native emitter (internal/permconfig/) resolves all permission blocks inside
// `vh-agent-harness update`'s render pipeline, so the recovery is simply to
// re-run update.
const overlayPermRecoveryCmd = "vh-agent-harness update"

// overlayPackRef names one active overlay pack that ships a permission-pack.jsonc.
type overlayPackRef struct {
	name string // overlay pack name (for human-readable errors)
	path string // absolute path to its permission-pack.jsonc
}

// checkOverlayPermissionState is a DETECTION-ONLY honesty check (P2-VERIFY-001
// Slice 1). It surfaces the silent "healthy-but-non-functional" overlay state.
// Since O5 (P2-PIPELINE-001 Slice 2) the Go-native emitter
// (internal/permconfig/) resolves overlay permissions inside the update render
// pipeline, so a clean `update` always produces resolved edges. This check
// catches the residual failure modes: a stale install from before the emitter,
// a hand-authored pack with a `__placeholder__` sentinel (Signal A; defensive —
// the scaffolder `overlay new` never emits it), or a permission-pack-declared
// agent whose `"<agent>": "allow"|"ask"` delegateFrom task edge is absent
// (Signal B; the primary detector). Either means the operator should re-run
// `vh-agent-harness update`.
//
// The check is READ-ONLY: it inspects the active overlays' permission-pack.jsonc
// files and opencode.jsonc for two resolver-has-not-run signals, and names the
// recovery command. It does NOT mutate any file.
//
// Core-only repos (no active overlays, or overlays without permission-packs) are
// SILENT — the check returns PASS so doctor stays HEALTHY.
func checkOverlayPermissionState(target string) checkResult {
	const name = "overlay-perm"

	// 1. No active overlays -> core-only -> resolver is not required -> silent PASS.
	overlays := activeOverlays(target)
	if len(overlays) == 0 {
		return checkResult{name: name, tier: tierPass,
			detail: "no active overlays (core-only) — permission resolver not required"}
	}

	// 2. Collect every active overlay that ships a permission-pack.jsonc. If none
	//    does, the resolver has nothing to resolve here -> silent PASS.
	var packs []overlayPackRef
	for _, ov := range overlays {
		p := filepath.Join(target, ".vh-agent-harness", "overlays", ov, "permission-pack.jsonc")
		if isRegularFile(p) {
			packs = append(packs, overlayPackRef{name: ov, path: p})
		}
	}
	if len(packs) == 0 {
		return checkResult{name: name, tier: tierPass,
			detail: fmt.Sprintf("%d active overlay(s), none carry a permission-pack.jsonc — resolver not required", len(overlays))}
	}

	// 3. opencode.jsonc is the surface the resolver rewrites. If it is absent the
	//    managed-drift check already FAILs the missing managed file; stay SKIP
	//    here rather than double-reporting existence as a content problem.
	data, err := os.ReadFile(filepath.Join(target, "opencode.jsonc"))
	if err != nil {
		return checkResult{name: name, tier: tierSkip,
			detail: "no opencode.jsonc (managed-drift reports absence)"}
	}
	cfg := string(data)

	// 4. Signal A (defensive) — the `__placeholder__` sentinel some hand-authored
	//    overlay packs use for unfilled permission buckets. The harness scaffolder
	//    (`overlay new`) writes resolved values, not this sentinel, so this branch
	//    is a belt-and-suspenders catch; Signal B below is the primary detector.
	//    Harmless when the literal never appears (no false-positive risk).
	if strings.Contains(cfg, "__placeholder__") {
		return checkResult{name: name, tier: tierFail,
			detail: unresolvedOverlayPermDetail("__placeholder__ present in opencode.jsonc")}
	}

	// 5. Signal B — the resolver injects each pack agent's delegateFrom edges as
	//    `"<agent>": "allow"|"ask"` task entries into the core orchestrators. A
	//    missing edge for any declared agent means the resolver has not run.
	agentKeys, parseErr := permissionPackAgentKeys(packs)
	if parseErr != nil {
		// A malformed pack is the schema/managed lint surfaces' concern; Signal A
		// was already checked above, so SKIP Signal B rather than mask Signal A or
		// fail on a parse detail outside this check's contract.
		return checkResult{name: name, tier: tierSkip,
			detail: fmt.Sprintf("permission-pack parse: %v (signal A checked, signal B skipped)", parseErr)}
	}
	var missing []string
	for _, k := range agentKeys {
		if !hasResolvedAgentEdge(cfg, k) {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		return checkResult{name: name, tier: tierFail,
			detail: unresolvedOverlayPermDetail(
				fmt.Sprintf("missing delegateFrom edges for agent(s): %s", strings.Join(missing, ", ")))}
	}
	return checkResult{name: name, tier: tierPass,
		detail: fmt.Sprintf("%d overlay agent(s) across %d pack(s) have resolved permission edges", len(agentKeys), len(packs))}
}

// unresolvedOverlayPermDetail renders the standard FAIL detail for the overlay-perm
// check: it always names the recovery command so an operator (or agent) can
// copy-paste it. reason is the specific signal that fired.
func unresolvedOverlayPermDetail(reason string) string {
	return fmt.Sprintf("unresolved overlay permissions (%s); run `%s` to resolve", reason, overlayPermRecoveryCmd)
}

// permissionPackAgentKeys reads each active pack's permission-pack.jsonc and
// returns the distinct agent keys declared under the top-level "agents" object,
// in first-seen order. Packs are JSONC (comments + trailing commas); parsing goes
// through the canonical string-aware internal/jsonc.Parse, which normalizes that
// noise without corrupting URL string literals, then walks ["agents"]. A pack that
// declares no "agents" object contributes nothing. A read/parse error short-circuits.
func permissionPackAgentKeys(packs []overlayPackRef) ([]string, error) {
	seen := map[string]bool{}
	var keys []string
	for _, pk := range packs {
		raw, err := os.ReadFile(pk.path)
		if err != nil {
			return nil, fmt.Errorf("read %s/permission-pack.jsonc: %w", pk.name, err)
		}
		doc, err := jsonc.Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("parse %s/permission-pack.jsonc: %w", pk.name, err)
		}
		agentsNode, ok := doc["agents"].(map[string]any)
		if !ok {
			continue // pack declares no agents; nothing to resolve for it
		}
		for k := range agentsNode {
			if !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
	}
	return keys, nil
}

// hasResolvedAgentEdge reports whether cfg (opencode.jsonc text) contains a
// resolved task entry for agent — i.e. `"agent": "allow"` or `"agent": "ask"`.
// The resolver injects these as delegateFrom edges into the core orchestrators'
// task blocks; their absence (only a deny or no entry) means unresolved. The
// match is tolerant of arbitrary whitespace around the colon. The agent name is
// regexp-escaped defensively even though overlay names are filesystem-safe.
func hasResolvedAgentEdge(cfg, agent string) bool {
	re := regexp.MustCompile(fmt.Sprintf(`"%s":\s*"(allow|ask)"`, regexp.QuoteMeta(agent)))
	return re.MatchString(cfg)
}

// harnessWrittenIgnorableDirs are subtrees the harness's own runtime and scripts
// create that must be gitignored or they get committed:
//   - per-project agent scratch (.opencode/state|sessions|plans|runs), kept in
//     sync with seamUnexpectedSkip (the drift "unexpected" scan);
//   - the __pycache__ dirs Python leaves next to every shipped .py script dir
//     (.opencode/scripts, .opencode/sys-scripts, and the skill script dirs).
//
// The shipped .gitignore covers all of them (a global __pycache__/ plus the
// runtime-state entries), but .gitignore is project_owned (seeded on greenfield,
// PRESERVED on adopt and freely hand-editable), so an adopted repo can silently
// start committing them. checkRuntimeStateGitignored WARNs in that case.
var harnessWrittenIgnorableDirs = []string{
	".opencode/state",
	".opencode/sessions",
	".opencode/plans",
	".opencode/runs",
	".opencode/scripts/__pycache__",
	".opencode/sys-scripts/__pycache__",
	".opencode/skills/bgshell-job/scripts/__pycache__",
	".opencode/skills/skill-creator/scripts/__pycache__",
}

// checkRuntimeStateGitignored WARNs when any harness-written dir is not ignored
// by git (runtime scratch + Python __pycache__). It shells to `git check-ignore`
// (the authoritative resolver: honors nested ignores, negations,
// core.excludesFile) against a probe path UNDER each dir so a `dir/` rule matches
// whether or not the dir currently exists. The check is a no-op (SKIP) outside a
// git work tree or when git is unavailable, and is WARN (never FAIL) so it never
// blocks a command.
func checkRuntimeStateGitignored(target string) checkResult {
	const name = "gitignore"
	if _, err := exec.LookPath("git"); err != nil {
		return checkResult{name: name, tier: tierSkip, detail: "git not on PATH"}
	}
	wt, err := exec.Command("git", "-C", target, "rev-parse", "--is-inside-work-tree").Output()
	if err != nil || strings.TrimSpace(string(wt)) != "true" {
		return checkResult{name: name, tier: tierSkip, detail: "not a git work tree"}
	}
	var notIgnored []string
	for _, d := range harnessWrittenIgnorableDirs {
		// Probe a path UNDER the dir so a `dir/` ignore rule matches even when
		// the dir does not yet exist on disk.
		runErr := exec.Command("git", "-C", target, "check-ignore", "-q", d+"/.probe").Run()
		if runErr == nil {
			continue // exit 0: ignored
		}
		if ee, ok := runErr.(*exec.ExitError); ok && ee.ExitCode() == 1 {
			notIgnored = append(notIgnored, d) // exit 1: NOT ignored
			continue
		}
		// exit 128 / other: indeterminate — do not guess, skip the whole check.
		return checkResult{name: name, tier: tierSkip,
			detail: fmt.Sprintf("git check-ignore failed: %v", runErr)}
	}
	if len(notIgnored) > 0 {
		return checkResult{name: name, tier: tierWarn, detail: fmt.Sprintf(
			"%d harness-written dir(s) NOT gitignored (e.g. %s/) — add to .gitignore so agent scratch / __pycache__ isn't committed",
			len(notIgnored), notIgnored[0])}
	}
	return checkResult{name: name, tier: tierPass,
		detail: fmt.Sprintf("%d harness-written dir(s) gitignored", len(harnessWrittenIgnorableDirs))}
}

// fieldErrs renders a slice of schema.FieldError into a compact string.
func fieldErrs(errs []schema.FieldError) string {
	out := make([]string, len(errs))
	for i, e := range errs {
		out[i] = fmt.Sprintf("%s: %s", e.Field, e.Message)
	}
	return strings.Join(out, "; ")
}

// truncDigest shortens a "sha256:<hex>" digest for readable doctor output.
func truncDigest(d string) string {
	if len(d) > 20 {
		return d[:20] + "…"
	}
	return d
}

// configRefRe matches `{file:...}` directives in opencode.jsonc. The captured
// path is repo-relative (with or without a leading "./").
var configRefRe = regexp.MustCompile(`\{file:([^}]+)\}`)

// checkConfigRefs verifies that every `{file:...}` reference in opencode.jsonc
// resolves to an existing file, and flags per-agent model files that exist but
// are empty (operator has not chosen a model yet). A missing referenced file
// breaks OpenCode's config load (FAIL); an empty agent-model file is a WARN
// whose consequence differs by agent, and the detail states it accurately for
// the install's actual state: a GENERAL agent falls back to OpenCode's default
// model until a model id is set. A commit-reviewer leaf depends on the roster:
// under an ACTIVE compiled roster with the session-model fallback selected, a
// seat that binds no model inherits the calling session's model (the review
// must disclose that by seat); in every other state the orchestrator refuses
// the whole dispatch while an ACTIVE reviewer leaf's model file is empty
// (prompt-level preflight; a registered-but-inactive seat is exempt — unless
// the roster a live review reads cannot be dispatched at all, in which case
// no seat is exempt and the clause names the file; see
// rosterRegisteredInactiveSeats). A referenced path that exists but cannot
// be read — a stat error other than not-exist (a symlink loop, a permission
// error), or an entry that is not a regular file — is reported as such,
// naming the path and the error: it is not absence, and `update` (the same
// operator) cannot seed or render over it, so the advice is never a bare
// "run `update`". The literal `<name>` example in the file's
// header comment is skipped.
//
// rosterRenderErr is the roster compile error of the managed-drift re-render
// this `doctor` run already performed (nil when the inputs compile, or the
// compiler is not selected). It decides only how a remedy for the artifact
// path is spoken in the compound state — see rosterCompoundRemedy.
func checkConfigRefs(target string) checkResult {
	return checkConfigRefsWithRoster(target, nil)
}

func checkConfigRefsWithRoster(target string, rosterRenderErr error) checkResult {
	const name = "config-refs"
	data, err := os.ReadFile(filepath.Join(target, "opencode.jsonc"))
	if err != nil {
		return checkResult{name: name, tier: tierSkip, detail: "no opencode.jsonc (not installed here)"}
	}
	var missing, unreadable, emptyModels []string
	seen := map[string]bool{}
	for _, m := range configRefRe.FindAllSubmatch(data, -1) {
		rel := strings.TrimPrefix(string(m[1]), "./")
		if rel == "" || strings.Contains(rel, "<") || seen[rel] {
			continue
		}
		seen[rel] = true
		info, statErr := os.Stat(filepath.Join(target, filepath.FromSlash(rel)))
		switch {
		case statErr == nil:
		case errors.Is(statErr, fs.ErrNotExist):
			missing = append(missing, rel)
			continue
		default:
			// Present, but not a file this check (or a config load, or
			// `update`'s seed) can get at.
			unreadable = append(unreadable, fmt.Sprintf("%s (%v)", rel, statErr))
			continue
		}
		if !info.Mode().IsRegular() {
			unreadable = append(unreadable, fmt.Sprintf("%s (it is %s)", rel, fileKind(info)))
			continue
		}
		if info.Size() == 0 && strings.HasPrefix(rel, ".local/config/agent-model/") {
			emptyModels = append(emptyModels, rel)
		}
	}
	if len(missing) > 0 {
		return checkResult{name: name, tier: tierFail, detail: fmt.Sprintf(
			"%d {file:} ref(s) point to missing files (e.g. %s) — OpenCode config load will fail; run `vh-agent-harness update`",
			len(missing), missing[0])}
	}
	if len(unreadable) > 0 {
		return checkResult{name: name, tier: tierFail, detail: fmt.Sprintf(
			"%d {file:} ref(s) cannot be read (%s) — OpenCode config load will fail; `vh-agent-harness update` cannot write over such an entry — remove or repair it by hand, then run `vh-agent-harness update`",
			len(unreadable), strings.Join(unreadable, "; "))}
	}
	if len(emptyModels) > 0 {
		// Same WARN tier either way; only the wording depends on WHICH
		// selectors are empty. The general-only sentence is the historical
		// text and stays true there. When a commit-reviewer leaf selector is
		// among the empty files, the blanket "agents fall back" claim is
		// false for that leaf, so the detail says what the roster will do:
		// refuse the dispatch (no fallback covers the seat), or inherit the
		// calling session's model (an active compiled roster with the
		// session-model fallback does).
		detail := fmt.Sprintf(
			"%d agent-model file(s) empty (e.g. %s) — set a model id; agents fall back to OpenCode's default until then",
			len(emptyModels), emptyModels[0])
		if seats := reviewerLeafSelectors(emptyModels); len(seats) > 0 {
			inherits := rosterFallbackCovers(target, seats)
			roster := rosterRegisteredInactiveSeats(target, seats, rosterRenderErr)
			var refused, inherited, exempt []string
			for _, seat := range seats {
				switch {
				case roster.inactive[seat]:
					exempt = append(exempt, seat)
				case inherits[seat]:
					inherited = append(inherited, seat)
				default:
					refused = append(refused, seat)
				}
			}
			var reviewer []string
			if len(refused) > 0 {
				// A roster the loader refuses names no active seat at all:
				// nothing is exempt there, and the clause must not promise
				// that some registered-but-inactive seat would be.
				exemptClause := "a registered-but-inactive seat is exempt"
				if !roster.loadable() {
					exemptClause = "the roster on disk cannot be dispatched, so no seat is exempt"
					if roster.unclassified {
						exemptClause = rosterUnclassifiedClause
					}
				}
				reviewer = append(reviewer, fmt.Sprintf(
					"commit-reviewer leaves never reach that fallback: the commit-reviewer orchestrator refuses the whole dispatch while an ACTIVE reviewer leaf's model file is empty (empty reviewer selector(s): %s; %s)",
					strings.Join(refused, ", "), exemptClause))
			}
			if len(inherited) > 0 {
				reviewer = append(reviewer, fmt.Sprintf(
					"reviewer seat(s) %s bind no model in the compiled roster and the session-model fallback is selected, so they inherit the calling session's model (the review must disclose that by seat; it is NOT a multi-model review) — run `vh-agent-harness update` so opencode.jsonc stops referencing their empty selector(s)",
					strings.Join(inherited, ", ")))
			}
			if roster.refusal != "" {
				reviewer = append(reviewer, roster.refusal)
			}
			if len(exempt) > 0 {
				reviewer = append(reviewer, fmt.Sprintf(
					"registered-but-inactive seat(s) %s never dispatch under the %s, so their empty selector(s) are exempt",
					strings.Join(exempt, ", "), roster.source))
			}
			detail = fmt.Sprintf("%d agent-model file(s) empty (e.g. %s) — set a model id. General agents fall back to OpenCode's default until then; %s",
				len(emptyModels), emptyModels[0], strings.Join(reviewer, "; "))
		}
		return checkResult{name: name, tier: tierWarn, detail: detail}
	}
	return checkResult{name: name, tier: tierPass, detail: fmt.Sprintf("%d {file:} ref(s) resolve", len(seen))}
}

// rosterFallbackCovers reports, per seat ID, whether an ACTIVE compiled roster
// covers the seat with the session-model fallback: the compiled artifact
// exists, it was compiled with core/review-session-model-fallback selected
// (roster.session_model_fallback), and the seat is registered ACTIVE with an
// `unresolved` model binding — the one state in which `update` emits NO
// `model` key for the seat and a review runs it on the calling session's
// model. Every other state (no compiled roster, fallback not selected, seat
// inactive, seat bound to a literal or a selector, artifact unreadable or
// outside the contract the reference loader enforces) is NOT covered: an
// inactive seat never dispatches, so there is no inheritance to disclose,
// and in every other case an empty selector means the orchestrator refuses
// the dispatch. The artifact is read through the ONE reader
// (resolver.ParseRosterArtifact), so an artifact no consumer can dispatch
// covers nothing here either — a membership-inconsistent one included: the
// loader raises on it before any seat inherits.
func rosterFallbackCovers(target string, seats []string) map[string]bool {
	covers := make(map[string]bool, len(seats))
	a := liveCompiledRoster(target)
	if a == nil || !a.Roster.SessionModelFallback {
		return covers
	}
	if onlyTiers, onlyActive := a.InconsistentMembership(); len(onlyTiers)+len(onlyActive) > 0 {
		return covers
	}
	for _, seat := range a.Roster.Seats {
		if seat.Active && seat.Model.Binding == resolver.ModelUnresolved {
			covers[seat.ID] = true
		}
	}
	return covers
}

// rosterSeatExemptions is what the roster a live review dispatches says
// about the empty reviewer selectors checkConfigRefs found.
type rosterSeatExemptions struct {
	// inactive maps each seat ID that is registered but never dispatches.
	inactive map[string]bool
	// source names the roster the exemptions come from, for the wording.
	source string
	// refusal is non-empty when the roster a live review would read cannot
	// be loaded or is one the reference loader refuses: no seat is exempt
	// then, and the clause names the file and the remedy.
	refusal string
	// unclassified reports that `doctor` could not classify the roster on
	// disk at all — the reader refused it while the reference loader may
	// well be dispatching it — so no seat is exempt here for that reason,
	// not because the roster cannot be dispatched.
	unclassified bool
}

func (r rosterSeatExemptions) loadable() bool {
	return r.refusal == ""
}

// rosterUnclassifiedClause is the exemption clause for a roster `doctor`
// cannot classify: it does not say the roster cannot be dispatched.
const rosterUnclassifiedClause = "`doctor` cannot classify the roster on disk, so no seat is exempt"

// rosterRegisteredInactiveSeats reports, per seat ID, whether the seat is
// registered-but-inactive under the roster a live review dispatches, and
// names that roster. Under a COMPILED roster — read through the ONE reader
// (resolver.ParseRosterArtifact) and checked for the membership rule the
// loader raises on — an inactive seat never dispatches, so its empty
// selector blocks nothing: checkConfigRefs exempts it from the refusal
// wording instead of claiming the orchestrator refuses. Only ids the
// artifact registers are exempt there: an id it does not register is
// unknown, not "inactive", and keeps the refusal wording.
//
// Without a compiled roster (none, the uncompiled placeholder, or a non-file
// entry the loader skips) the legacy two-file roster decides, exactly as the
// reference loader does: a seat outside the active tiers of the shipped base
// merged with the legacy override never dispatches either, and an empty
// selector of such a seat is exempt by the same reasoning. The active seats
// come from loadLegacyRoster — the guide twin of the loader's additive
// merge — so a tiers-only legacy override counts here as it does for a live
// review.
//
// A roster the loader RAISES on is neither: a compiled artifact that is not
// a readable roster (or whose tiers and seats disagree), and a two-file
// roster that cannot be loaded, are refused by a live review before any seat
// dispatches. Such a roster is reported as a refusal — every empty reviewer
// selector keeps the refusal wording and the clause names the file — never
// as a fall-through to the legacy roster, which is not what a review reads.
//
// A compiled artifact the loader ACCEPTS but this reader refuses is a third
// state (resolver.RosterRefusalReaderOnly — README.agent.md, "Known limits in
// this release"): a live review keeps dispatching it while `doctor` cannot
// say which of its seats is active, so no seat is exempt and no seat inherits
// HERE, and the refusal says that instead of claiming the roster cannot be
// dispatched. A document this reader cannot parse at all is reported the same
// way, claiming neither outcome. A document that breaks such a reader-only
// rule AND the membership rule is one the loader refuses too
// (resolver.ErrRosterMembershipInconsistent): the clause names both.
//
// The remedy every refusal names is derived from what the next `update`
// does to the artifact path (rosterUpdateDispositionFor — the live profile,
// the way a recurring render resolves it): it rewrites a readable file only
// while it renders the path or resets a well-formed compiled artifact. In the
// compound state (rosterRenderErr is a roster compile error) the clause is
// spoken only as the step after the input is fixed (rosterCompoundRemedy) —
// the same wording the review-roster section speaks.
func rosterRegisteredInactiveSeats(target string, seats []string, rosterRenderErr error) rosterSeatExemptions {
	out := rosterSeatExemptions{inactive: make(map[string]bool, len(seats))}
	rel := resolver.RosterArtifactRelPath
	remedy := func(fault rosterArtifactFault) string {
		clause := rosterArtifactRemedy(rel, rosterUpdateDispositionFor(target), fault)
		return rosterCompoundRemedy(clause, asRosterRenderError(rosterRenderErr))
	}
	raw, entry, info, readErr := readRosterArtifactEntry(target)
	switch {
	case info != nil:
		// A non-file entry: the loader tests is_file() first and skips it —
		// the legacy path. (Never opened: see readRosterArtifactEntry.)
	case entry == rosterArtifactAbsent:
		// No artifact at the path: the legacy two-file roster decides.
	case readErr != nil:
		// A regular file the review cannot open raises in the loader.
		out.refusal = fmt.Sprintf(
			"%s cannot be read (%v), so the review consumers refuse to dispatch on it and no seat counts as inactive — %s",
			rel, readErr, remedy(rosterFaultUnreadable))
		return out
	default:
		a, parseErr := resolver.ParseRosterArtifact(raw)
		switch {
		case parseErr != nil && resolver.RosterRefusalOf(parseErr) == resolver.RosterRefusalLegacyPath:
			// An uncompiled document at a roster section version this
			// binary does not read: the reference loader skips it like any
			// other uncompiled one, so the legacy two-file roster decides
			// (below).
		case errors.Is(parseErr, resolver.ErrRosterMembershipInconsistent):
			out.refusal = fmt.Sprintf(
				"%s on disk is inconsistent (its active tiers and roster.seats disagree), so the review consumers refuse to dispatch it and no seat counts as inactive — this reader refuses it too (%s) — %s",
				rel, rosterOneLine(parseErr.Error()), remedy(rosterFaultContent))
			return out
		case parseErr != nil && resolver.RosterRefusalOf(parseErr) == resolver.RosterRefusalReaderOnly:
			out.refusal = fmt.Sprintf(
				"%s on disk is a compiled roster the reference loader keeps dispatching, but `doctor` refuses to classify it (%s), so no seat counts here as inactive or as inheriting — %s",
				rel, rosterOneLine(parseErr.Error()), remedy(rosterFaultContent))
			out.unclassified = true
			return out
		case parseErr != nil && resolver.RosterRefusalOf(parseErr) != resolver.RosterRefusalConsumers:
			out.refusal = fmt.Sprintf(
				"%s on disk is not valid JSON for this reader (%s), so `doctor` cannot say whether a live review dispatches it and counts no seat as inactive — %s",
				rel, rosterOneLine(parseErr.Error()), remedy(rosterFaultContent))
			out.unclassified = true
			return out
		case parseErr != nil:
			out.refusal = fmt.Sprintf(
				"%s on disk is not a readable compiled roster (%s), so the review consumers refuse to dispatch it and no seat counts as inactive — %s",
				rel, rosterOneLine(parseErr.Error()), remedy(rosterFaultContent))
			return out
		case a.Roster.Compiled:
			if onlyTiers, onlyActive := a.InconsistentMembership(); len(onlyTiers)+len(onlyActive) > 0 {
				out.refusal = fmt.Sprintf(
					"%s on disk is inconsistent (its active tiers and roster.seats disagree), so the review consumers refuse to dispatch it and no seat counts as inactive — %s",
					rel, remedy(rosterFaultContent))
				return out
			}
			registered := map[string]bool{}
			for _, seat := range a.Roster.Seats {
				registered[seat.ID] = true
				if !seat.Active {
					out.inactive[seat.ID] = true
				}
			}
			for _, seat := range seats {
				if !registered[seat] {
					delete(out.inactive, seat)
				}
			}
			out.source = "compiled roster"
			return out
		}
		// The uncompiled placeholder: the loader takes the legacy path.
	}
	st := loadLegacyRoster(target)
	if !st.loadable() {
		out.refusal = fmt.Sprintf(
			"the legacy roster cannot be loaded — %s (%s) — the review consumers refuse to dispatch on it and no seat counts as inactive; %s; then restart opencode",
			st.invalid, st.reason, st.remedy())
		return out
	}
	active := map[string]bool{}
	for _, id := range st.active {
		active[id] = true
	}
	for _, seat := range seats {
		if !active[seat] {
			out.inactive[seat] = true
		}
	}
	out.source = "legacy two-file roster"
	return out
}

// reviewerLeafModelPrefix is the repo-relative selector path PREFIX shared by
// every commit-reviewer LEAF model file. It is matched by prefix, so it
// covers the five shipped seats (commit-reviewer-a..e) AND every declared
// project-named seat (commit-reviewer-<slot>), however many are registered.
// The orchestrator's own selector, if one is ever added, carries no seat
// suffix and therefore does not match.
const reviewerLeafModelPrefix = ".local/config/agent-model/commit-reviewer-"

// reviewerLeafSelectors filters a list of empty agent-model paths down to the
// commit-reviewer leaf selectors and returns their seat ids (for example
// "commit-reviewer-a"). Only the selector NAME is inspected — review-tiers.json
// is not read — so a registered-but-inactive seat is listed as well; callers
// that render the result must not claim every listed seat blocks dispatch.
func reviewerLeafSelectors(emptyModels []string) []string {
	var seats []string
	for _, rel := range emptyModels {
		if seat, ok := strings.CutPrefix(rel, reviewerLeafModelPrefix); ok && seat != "" {
			seats = append(seats, "commit-reviewer-"+seat)
		}
	}
	return seats
}

// autoGateOverlayName is the overlay-pack name the auto-classifier config check
// keys on. It matches the overlays: list entry the operator adds in
// vh-harness-profile.yml to opt into the pilot.
const autoGateOverlayName = "auto-classifier-pilot"

// autoGateFile names one of the up-to-6 config files the auto-classifier check
// inspects. level is "project-local", "project", or "user"; kind is "plugin"
// (auto-gate-config.json) or "llm" (auto-gate-llm.json). The "project-local"
// level names the gitignored `.local.json` shallow-override companion to each
// committed project file (defaults < user < committed-project < project-local).
type autoGateFile struct {
	level string // "project-local" | "project" | "user"
	kind  string // "plugin" | "llm"
	path  string // absolute path to the file
}

// label renders a stable, human-readable identifier for a finding: it names the
// level + kind + basename so an operator knows exactly which of the 6 files to
// fix. Project and user files share basenames, so the level prefix is what
// disambiguates them (the project-local level carries the `.local` basename).
func (f autoGateFile) label() string {
	return fmt.Sprintf("%s %s (%s)", f.level, f.kind, filepath.Base(f.path))
}

// checkAutoGateConfig validates the SHAPE (field set + types + enums) of the
// auto-classifier-pilot overlay's config files, then cross-validates the
// EFFECTIVE mode against the EFFECTIVE LLM config. Modeled on
// checkOverlayPermissionState: it is a no-op (SKIP) when the overlay is
// unselected AND no config files are present, and validates each present file
// standalone for shape (it does NOT reimplement the JS coerce/normalize
// logic). Missing optional files are never shape failures — LLM config is
// normally absent (live mode only) and plugin config defaults apply on absence
// — but a PRESENT-but-invalid file (corrupt JSON, wrong type, bad enum) FAILs.
//
// After the shape pass, step 4b applies a four-level (project-local overrides
// committed-project overrides user) merge to compute the effective mode +
// effective LLM fields and FAILs when the selected mode's runtime requirements
// are unmet (e.g. mode=live with no top-level model, mode=live-tiered with
// no/empty leaves[]). This is a SEMANTIC check, not a shape check: it mirrors
// what the JS plugin requires at runtime (see the runtime authority below) so
// doctor catches mode↔LLM mismatches BEFORE the runtime fail-close. It does NOT
// resolve env vars (an env-var NAME counts as present); audit/enforce are
// exempt (they make no LLM call).
//
// Dual trigger: overlay-unselected + no-files → SKIP (clean no-op);
// overlay-unselected + corrupt-file-present → FAIL (safety net so a stale file
// does not silently break a selected-in-another-worktree config);
// overlay-selected → validate every present file.
//
// It does NOT shell out to the JS plugin (no precedent; doctor's only shell-outs
// are git + a node version probe) and does NOT resolve env vars
// (modelEndpointEnv/apiKeyEnv) — it is a SHAPE lint, not a semantic resolver.
//
// DRIFT CONTRACT — SCHEMA SOURCE OF TRUTH is the JS plugin:
//
//	templates/overlays/auto-classifier-pilot/plugins/auto-tool-gate.js
//	  - DEFAULT_PLUGIN_CONFIG  (~L376-385): the plugin-config field set + defaults
//	  - DEFAULT_LLM_CONFIG     (~L403-413): the LLM-config field set + defaults
//	  - normalizePluginConfig  (~L480-521): plugin field type/enum rules
//	  - normalizeLlmConfig     (~L543-588): LLM field type/range rules
//	  - RUNTIME MODE REQUIREMENTS (step 4b cross-validation authority):
//	    normalizeLlmConfig (~L541-585) supplies a non-empty default
//	    modelEndpointEnv ("AUTO_GATE_MODEL_ENDPOINT", ~L403) whenever the merged
//	    config lacks one, so the endpoint NAME is never empty post-normalize.
//	    mode=live        -> top-level model (gate ~L1057 "no model"); the
//	                        endpoint check (~L1048) never fires post-normalize
//	                        (the env VALUE is resolved in classifyLive). doctor
//	                        applies the same default (autoGateEffectiveEndpoint)
//	                        so a model-only config is not false-FAILed.
//	    mode=live-tiered -> leaves[] with a well-formed leaf (model + endpoint
//	                        form; default endpoint env applies per leaf)
//	                        (gate ~L1515-1533 "no leaves" when none well-formed)
//	    mode=audit|enforce -> no LLM config read (exempt from cross-check)
//
// This Go check reimplements only the SCHEMA ENVELOPE (field set + types +
// enums), NOT the coerce/normalize logic (e.g. _normNonNegInt accepting a
// numeric string is a JS normalize concern; doctor treats a non-number as a
// wrong-type FAIL). A future JS schema change (field added/removed/retyped or an
// enum widened) MUST be mirrored in the known-field slices (autoGatePlugin/
// LlmKnownFields — the unknown-field WARN source of truth) + the per-field
// switch cases below, AND in the pinning tests (TestAutoGateConfig_Plugin/
// LlmKnownFieldsPinned). The SELF-ENFORCING drift contract is
// TestAutoGateConfig_SchemaParityWithJSSource, which parses the live JS source
// (DEFAULT_PLUGIN_CONFIG / DEFAULT_LLM_CONFIG) and fails if its top-level field
// set diverges from the Go known-field slices — so a JS schema change that
// forgets Go breaks the parity test rather than silently WARN-ing on a valid
// new field. The header comment + those tests are the cross-reference so a JS
// schema change visibly breaks the Go test.
//
// XDG parity: Go's os.UserConfigDir() returns $XDG_CONFIG_HOME (if non-empty)
// else $HOME/.config on Unix — matching the JS userConfigDir()
// (process.env.XDG_CONFIG_HOME || path.join(os.homedir(), ".config")) then joined
// with "vh-agent-harness". The two diverge only on Windows (Go returns
// %AppData%; JS stays on the XDG/HOME rule), which is outside the Linux/macOS dev
// container this check runs in.
func checkAutoGateConfig(target string) checkResult {
	const name = "auto-classifier"

	// 1. Resolve candidate files (up to 6: project-local plugin/llm + committed
	//    project plugin/llm + user plugin/llm). User-level resolution via
	//    os.UserConfigDir(); on error, skip user-level rather than failing the
	//    whole check on an XDG resolution problem. The project-local candidates
	//    name the gitignored `.local.json` override companions (absent by
	//    default → valid/silent → legacy three-level behavior).
	var candidates []autoGateFile
	candidates = append(candidates,
		autoGateFile{level: "project", kind: "plugin", path: filepath.Join(target, ".opencode", "repo-configs", "auto-gate-config.json")},
		autoGateFile{level: "project", kind: "llm", path: filepath.Join(target, ".opencode", "repo-configs", "auto-gate-llm.json")},
		autoGateFile{level: "project-local", kind: "plugin", path: filepath.Join(target, ".opencode", "repo-configs", "auto-gate-config.local.json")},
		autoGateFile{level: "project-local", kind: "llm", path: filepath.Join(target, ".opencode", "repo-configs", "auto-gate-llm.local.json")},
	)
	if userDir, err := os.UserConfigDir(); err == nil {
		candidates = append(candidates,
			autoGateFile{level: "user", kind: "plugin", path: filepath.Join(userDir, "vh-agent-harness", "auto-gate-config.json")},
			autoGateFile{level: "user", kind: "llm", path: filepath.Join(userDir, "vh-agent-harness", "auto-gate-llm.json")},
		)
	}

	// 2. Determine trigger: overlay selection + any-present on disk.
	selected := slices.Contains(activeOverlays(target), autoGateOverlayName)
	anyPresent := false
	for _, c := range candidates {
		if isRegularFile(c.path) {
			anyPresent = true
			break
		}
	}

	// 3. Short-circuit: unselected + no files → clean no-op.
	if !selected && !anyPresent {
		return checkResult{name: name, tier: tierSkip,
			detail: "overlay not selected; no config files present"}
	}

	// 4. Validate each present file standalone (each file must be independently
	//    well-formed). Accumulate FAIL-level and WARN-level findings across all
	//    present files. Successfully-parsed docs are also retained, keyed by
	//    level, so step 4b can resolve EFFECTIVE (four-level-merged) values for
	//    the mode↔LLM cross-validation. A file that fails to parse is NOT
	//    retained — its shape FAIL already covers it, and there is no doc to
	//    merge.
	var fails, warns []string
	// validatedPaths collects the level + absolute path of each present file
	// that parsed cleanly, so the PASS detail can list WHERE the files live
	// (project-local / project / user) instead of a bare count. A repo-scoped
	// search cannot reconcile a count; the incident 2026-08-06 burned ~4 turns
	// because the two valid files were under ~/.config (user level), invisible
	// to a repo search — surfacing the path here makes that level readable.
	var validatedPaths []string
	pluginDocs := map[string]map[string]any{} // level ("project-local"/"project"/"user") -> parsed plugin doc
	llmDocs := map[string]map[string]any{}    // level ("project-local"/"project"/"user") -> parsed llm doc
	for _, c := range candidates {
		if !isRegularFile(c.path) {
			continue // absent optional file — not a failure
		}
		validatedPaths = append(validatedPaths, fmt.Sprintf("%s: %s", c.level, c.path))
		raw, rerr := os.ReadFile(c.path)
		if rerr != nil {
			fails = append(fails, fmt.Sprintf("%s: unreadable: %v", c.label(), rerr))
			continue
		}
		var doc map[string]any
		if jerr := json.Unmarshal(raw, &doc); jerr != nil {
			fails = append(fails, fmt.Sprintf("%s: invalid JSON: %v", c.label(), jerr))
			continue
		}
		if doc == nil {
			// JSON `null` decodes to a nil map: treat as not-a-JSON-object.
			fails = append(fails, fmt.Sprintf("%s: top-level value is not a JSON object", c.label()))
			continue
		}
		if c.kind == "plugin" {
			pluginDocs[c.level] = doc
		} else {
			llmDocs[c.level] = doc
		}
		ff, fw := validateAutoGateFile(c.kind, doc)
		for _, m := range ff {
			fails = append(fails, fmt.Sprintf("%s: %s", c.label(), m))
		}
		for _, m := range fw {
			warns = append(warns, fmt.Sprintf("%s: %s", c.label(), m))
		}
	}

	// 4b. Cross-validate the EFFECTIVE mode against the EFFECTIVE LLM config.
	//     Step 4 lints each file's SHAPE independently; it does NOT check that
	//     the LLM config carries the fields the selected mode requires at
	//     runtime. The auto-gate plugin is the runtime authority (see DRIFT
	//     CONTRACT): mode=live reads top-level model+modelEndpoint (fail-closes
	//     "no model"; the "no modelEndpoint" gate never fires post-normalize
	//     because normalizeLlmConfig defaults modelEndpointEnv to
	//     "AUTO_GATE_MODEL_ENDPOINT"); mode=live-tiered reads leaves[]
	//     (fail-closes "no leaves" when no leaf is well-formed); audit/enforce
	//     make no LLM call. The endpoint helpers apply the same default so
	//     doctor does not false-FAIL a model-only config the runtime accepts
	//     (the env VALUE is resolved at call time, not by doctor). This step
	//     catches the mismatch BEFORE runtime, using the same four-level
	//     (project-local overrides project overrides user) layering the plugin
	//     applies. It runs only
	//     when at least one plugin config was successfully parsed — no plugin
	//     doc means there is no mode to cross-check (the short-circuit at step
	//     3 already handled the no-files case).
	if len(pluginDocs) > 0 {
		mode := autoGateEffectiveString(pluginDocs, "mode", "audit")
		switch mode {
		case "live":
			model := autoGateEffectiveString(llmDocs, "model", "")
			endpoint := autoGateEffectiveEndpoint(llmDocs)
			if model == "" || endpoint == "" {
				fails = append(fails,
					"mode=live requires LLM config with non-empty model "+
						"(modelEndpoint/modelEndpointEnv default to AUTO_GATE_MODEL_ENDPOINT when omitted); runtime would fail-close "+
						"(run 'vh-agent-harness overlay docs auto-classifier-pilot' for configuration reference)")
			}
		case "live-tiered":
			leaves := autoGateEffectiveLeaves(llmDocs)
			if len(leaves) == 0 {
				fails = append(fails,
					"mode=live-tiered requires LLM config with non-empty leaves[]; runtime would fail-close "+
						"(run 'vh-agent-harness overlay docs auto-classifier-pilot' for configuration reference)")
			} else if !autoGateLeafHasModelAndEndpoint(leaves) {
				fails = append(fails,
					"mode=live-tiered: no leaf in leaves[] has a non-empty model "+
						"(modelEndpoint/modelEndpointEnv default to AUTO_GATE_MODEL_ENDPOINT per leaf); runtime would fail-close "+
						"(run 'vh-agent-harness overlay docs auto-classifier-pilot' for configuration reference)")
			}
		}
	}

	// 5. Aggregate: any FAIL → tierFail; else any WARN → tierWarn; else PASS.
	sort.Strings(fails)
	sort.Strings(warns)
	sort.Strings(validatedPaths)
	switch {
	case len(fails) > 0:
		return checkResult{name: name, tier: tierFail, detail: strings.Join(fails, "; ")}
	case len(warns) > 0:
		return checkResult{name: name, tier: tierWarn, detail: strings.Join(warns, "; ")}
	default:
		// PASS detail lists each validated file's level + path so an operator
		// (or coordinator) can reconcile WHERE the files live, including the
		// user-level case (under ~/.config) that a repo-scoped search misses.
		return checkResult{name: name, tier: tierPass,
			detail: fmt.Sprintf("%d config file(s) shape-valid: %s", len(validatedPaths), strings.Join(validatedPaths, "; "))}
	}
}

// validateAutoGateFile dispatches to the per-kind validator. kind is "plugin"
// (auto-gate-config.json) or "llm" (auto-gate-llm.json). Returns fail-level then
// warn-level findings for the single file (without the file label, which the
// caller prepends).
func validateAutoGateFile(kind string, doc map[string]any) (fails, warns []string) {
	if kind == "llm" {
		return validateAutoGateLlmConfig(doc)
	}
	return validateAutoGatePluginConfig(doc)
}

// autoGatePluginKnownFields is the top-level field set the plugin-config
// validator accepts — the SCHEMA ENVELOPE of DEFAULT_PLUGIN_CONFIG in
// auto-tool-gate.js. It is the single source of truth for the unknown-field
// (WARN) detection; the per-field type/enum rules live in the switch below.
// TestAutoGateConfig_SchemaParityWithJSSource pins this slice against the live
// JS source so a JS schema change that forgets to update Go fails the parity
// test rather than silently WARN-ing on a valid new field.
var autoGatePluginKnownFields = []string{
	"enabled", "mode", "stubVerdict", "promptFile",
	"replyMode", "onUncertain", "harnessContext", "guides",
}

// validateAutoGatePluginConfig lints the field set + types + enums of a parsed
// auto-gate-config.json object (the SCHEMA ENVELOPE only). See the DRIFT
// CONTRACT on checkAutoGateConfig.
func validateAutoGatePluginConfig(doc map[string]any) (fails, warns []string) {
	for k, v := range doc {
		if !slices.Contains(autoGatePluginKnownFields, k) {
			warns = append(warns, fmt.Sprintf("unknown field %q", k))
			continue
		}
		switch k {
		case "enabled", "harnessContext", "guides":
			if _, ok := v.(bool); !ok {
				fails = append(fails, fmt.Sprintf("%s: wrong type %s (want bool)", k, jsonTypeName(v)))
			}
		case "promptFile":
			if _, ok := v.(string); !ok {
				fails = append(fails, fmt.Sprintf("%s: wrong type %s (want string)", k, jsonTypeName(v)))
			}
		case "mode":
			if s, ok := v.(string); ok {
				if !slices.Contains([]string{"audit", "enforce", "live", "live-tiered"}, s) {
					fails = append(fails, fmt.Sprintf("%s: bad enum %q (want one of audit|enforce|live|live-tiered)", k, s))
				}
			} else {
				fails = append(fails, fmt.Sprintf("%s: wrong type %s (want string)", k, jsonTypeName(v)))
			}
		case "stubVerdict":
			if s, ok := v.(string); ok {
				if !slices.Contains([]string{"block", "allow", "fail"}, s) {
					fails = append(fails, fmt.Sprintf("%s: bad enum %q (want one of block|allow|fail)", k, s))
				}
			} else {
				fails = append(fails, fmt.Sprintf("%s: wrong type %s (want string)", k, jsonTypeName(v)))
			}
		case "replyMode":
			if s, ok := v.(string); ok {
				if !slices.Contains([]string{"once", "always"}, s) {
					fails = append(fails, fmt.Sprintf("%s: bad enum %q (want one of once|always)", k, s))
				}
			} else {
				fails = append(fails, fmt.Sprintf("%s: wrong type %s (want string)", k, jsonTypeName(v)))
			}
		case "onUncertain":
			if s, ok := v.(string); ok {
				if !slices.Contains([]string{"reject", "passthrough"}, s) {
					fails = append(fails, fmt.Sprintf("%s: bad enum %q (want one of reject|passthrough)", k, s))
				}
			} else {
				fails = append(fails, fmt.Sprintf("%s: wrong type %s (want string)", k, jsonTypeName(v)))
			}
		}
	}
	return fails, warns
}

// autoGateLlmKnownFields is the top-level field set the LLM-config validator
// accepts — the SCHEMA ENVELOPE of DEFAULT_LLM_CONFIG in auto-tool-gate.js. It
// is the single source of truth for the unknown-field (WARN) detection; the
// per-field type/range rules live in the switch below.
// TestAutoGateConfig_SchemaParityWithJSSource pins this slice against the live
// JS source (see autoGatePluginKnownFields for the full rationale).
var autoGateLlmKnownFields = []string{
	"modelEndpoint", "modelEndpointEnv", "model", "apiKey", "apiKeyEnv",
	"timeoutMs", "maxRetries", "retryDelayMs", "leaves",
}

// validateAutoGateLlmConfig lints the field set + types + ranges of a parsed
// auto-gate-llm.json object (the SCHEMA ENVELOPE only). See the DRIFT CONTRACT on
// checkAutoGateConfig. The `leaves` array is checked SHALLOWLY: each element must
// be a JSON object (non-object → WARN); leaf field types are NOT deep-recurse'd.
func validateAutoGateLlmConfig(doc map[string]any) (fails, warns []string) {
	for k, v := range doc {
		if !slices.Contains(autoGateLlmKnownFields, k) {
			warns = append(warns, fmt.Sprintf("unknown field %q", k))
			continue
		}
		switch k {
		case "modelEndpoint", "modelEndpointEnv", "model", "apiKey", "apiKeyEnv":
			if _, ok := v.(string); !ok {
				fails = append(fails, fmt.Sprintf("%s: wrong type %s (want string)", k, jsonTypeName(v)))
			}
		case "timeoutMs":
			n, ok := asJSONNumber(v)
			if !ok {
				fails = append(fails, fmt.Sprintf("%s: wrong type %s (want number)", k, jsonTypeName(v)))
			} else if !(n > 0) {
				fails = append(fails, fmt.Sprintf("%s: must be > 0 (got %v)", k, numberDisplay(v)))
			}
		case "maxRetries", "retryDelayMs":
			n, ok := asJSONNumber(v)
			if !ok {
				fails = append(fails, fmt.Sprintf("%s: wrong type %s (want number)", k, jsonTypeName(v)))
			} else if n < 0 || n != math.Trunc(n) {
				fails = append(fails, fmt.Sprintf("%s: must be a non-negative integer (got %v)", k, numberDisplay(v)))
			}
		case "leaves":
			arr, ok := v.([]any)
			if !ok {
				fails = append(fails, fmt.Sprintf("%s: wrong type %s (want array)", k, jsonTypeName(v)))
				continue
			}
			for i, el := range arr {
				if _, ok := el.(map[string]any); !ok {
					warns = append(warns, fmt.Sprintf("%s[%d]: not a JSON object (want object)", k, i))
				}
			}
		}
	}
	return fails, warns
}

// asJSONNumber reports whether v is a JSON number. encoding/json unmarshals every
// JSON number into a float64 when decoding into map[string]any, so float64 is the
// only number carrier here. bool / string / nil / object / array all return
// (0,false). An integer-constrained field accepts a float64 with a zero fraction
// part (e.g. 2.0); the fraction check is the caller's responsibility.
func asJSONNumber(v any) (float64, bool) {
	n, ok := v.(float64)
	return n, ok
}

// jsonTypeName renders the JSON-level type name for a decoded value, used in
// fail messages so the operator sees the JSON type (not the Go type). A Go bool
// is JSON "boolean"; a float64 is JSON "number"; nil is JSON "null"; []any /
// map[string]any are "array"/"object"; everything else falls back to its Go type.
func jsonTypeName(v any) string {
	switch v.(type) {
	case bool:
		return "boolean"
	case float64:
		return "number"
	case string:
		return "string"
	case nil:
		return "null"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return fmt.Sprintf("%T", v)
	}
}

// numberDisplay renders a numeric value for a fail message. It mirrors the
// original JSON spelling where possible: a float64 with a zero fraction shows as
// an integer (so "2.0" reads "2", not "2.000000"), otherwise the raw value.
func numberDisplay(v any) any {
	if n, ok := v.(float64); ok {
		if n == math.Trunc(n) {
			return int64(n)
		}
		return n
	}
	return v
}

// --- auto-gate mode↔LLM cross-validation helpers (checkAutoGateConfig step 4b) ---
//
// These resolve EFFECTIVE values across the four-level (project-local overrides
// committed-project overrides user) config layering the JS plugin applies at
// runtime. "Present" means the level's doc was successfully parsed AND the field
// key exists in it. The endpoint helpers apply the DEFAULT_LLM_CONFIG default
// for modelEndpointEnv (autoGateDefaultModelEndpointEnv = "AUTO_GATE_MODEL_ENDPOINT")
// when no level contributes an explicit endpoint form — this mirrors the
// runtime's normalizeLlmConfig (auto-tool-gate.js ~L541-585), which supplies that
// default so the live preflight's "no modelEndpoint" check (~L1048) never fires
// on a config that omits an explicit endpoint. They do NOT resolve env vars (an
// env-var NAME counts as present): doctor lints config FILES, so a config that
// passes may still fail-close at runtime if the named env var is unset — that
// is an environment concern, not a config-shape concern. See the DRIFT CONTRACT
// on checkAutoGateConfig.

// autoGateDefaultModelEndpointEnv is the DEFAULT_LLM_CONFIG default for the
// modelEndpointEnv field (auto-tool-gate.js ~L403). The runtime's
// normalizeLlmConfig applies it whenever the merged config lacks a non-empty
// modelEndpointEnv, so the live preflight never fail-closes on a missing
// endpoint NAME (the env VALUE is resolved at call time inside classifyLive).
// doctor mirrors this so a config the runtime accepts (e.g. a model-only
// {"model":"m"} under mode=live) is not false-FAILed. DRIFT: if the JS default
// changes, update this constant — the field-set parity test
// (TestAutoGateConfig_SchemaParityWithJSSource) does NOT pin default values;
// the default-reliance tests exercise the behavior but not the literal.
const autoGateDefaultModelEndpointEnv = "AUTO_GATE_MODEL_ENDPOINT"

// autoGateNonEmptyString returns doc[field] when it is a non-empty string, else
// "". A missing key, a non-string value (the shape validator owns wrong-type
// FAILs), or an empty string all return "".
func autoGateNonEmptyString(doc map[string]any, field string) string {
	if v, ok := doc[field]; ok {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	return ""
}

// autoGateEffectiveString resolves a string field across the four-level
// (project-local overrides committed-project overrides user) layering. A level
// contributes its value when its doc was parsed AND the field key exists AND the
// value is a string; a present-but-empty string IS returned (it is a present
// override, even if empty), and a present-but-wrong-type value stops the walk
// and returns def (the shape validator already FAILs on the wrong type — do not
// silently fall through to a lower level's value that the wrong-typed higher
// field was meant to override).
func autoGateEffectiveString(docs map[string]map[string]any, field, def string) string {
	for _, lvl := range []string{"project-local", "project", "user"} {
		d, ok := docs[lvl]
		if !ok {
			continue
		}
		v, ok := d[field]
		if !ok {
			continue
		}
		if s, ok := v.(string); ok {
			return s
		}
		return def // present but wrong type — shape validator owns this
	}
	return def
}

// autoGateEffectiveEndpoint resolves the effective model endpoint across the
// four-level layering, honoring the dual-form fields modelEndpoint (literal URL)
// / modelEndpointEnv (env-var NAME) where the literal wins over the env-var name
// within a level. When no level contributes a non-empty literal or env-var name,
// it returns the DEFAULT_LLM_CONFIG default modelEndpointEnv
// (autoGateDefaultModelEndpointEnv) — mirroring normalizeLlmConfig, which
// supplies that default so the live preflight never fail-closes on a missing
// endpoint NAME. The result is therefore never empty (an env-var NAME always
// applies); the env VALUE is resolved at call time inside classifyLive, so a
// passing config may still fail-close at runtime if the named env var is unset.
func autoGateEffectiveEndpoint(docs map[string]map[string]any) string {
	for _, lvl := range []string{"project-local", "project", "user"} {
		d, ok := docs[lvl]
		if !ok {
			continue
		}
		if s := autoGateNonEmptyString(d, "modelEndpoint"); s != "" {
			return s
		}
		if s := autoGateNonEmptyString(d, "modelEndpointEnv"); s != "" {
			return s
		}
	}
	return autoGateDefaultModelEndpointEnv
}

// autoGateEffectiveLeaves resolves the effective leaves array across the
// four-level layering. Returns the highest-level leaves when present (an explicit
// [] is a present override, even when empty), else the next lower level's leaves,
// else nil. A present-but-wrong-type value returns nil (the shape validator owns
// it).
func autoGateEffectiveLeaves(docs map[string]map[string]any) []any {
	for _, lvl := range []string{"project-local", "project", "user"} {
		d, ok := docs[lvl]
		if !ok {
			continue
		}
		v, ok := d["leaves"]
		if !ok {
			continue
		}
		if arr, ok := v.([]any); ok {
			return arr
		}
		return nil // present but wrong type — shape validator owns it
	}
	return nil
}

// autoGateLeafHasEndpoint reports whether a leaf has a non-empty endpoint form,
// applying the DEFAULT_LLM_CONFIG default for modelEndpointEnv when the leaf
// specifies neither a literal modelEndpoint nor an explicit modelEndpointEnv.
// This mirrors normalizeLlmConfig, which normalizes each leaf through the same
// field rules as the top-level config (auto-tool-gate.js ~L577-584) so a
// model-only leaf is well-formed at runtime (its modelEndpointEnv defaults to
// autoGateDefaultModelEndpointEnv).
func autoGateLeafHasEndpoint(leaf map[string]any) bool {
	if autoGateNonEmptyString(leaf, "modelEndpoint") != "" {
		return true
	}
	if autoGateNonEmptyString(leaf, "modelEndpointEnv") != "" {
		return true
	}
	return autoGateDefaultModelEndpointEnv != ""
}

// autoGateLeafHasModelAndEndpoint reports whether any leaf in the array is
// well-formed for runtime use: a non-empty model AND a non-empty endpoint form
// (literal modelEndpoint, explicit modelEndpointEnv, or the DEFAULT_LLM_CONFIG
// default modelEndpointEnv). This mirrors the JS wellFormedLeaves filter
// (auto-tool-gate.js ~L1515-1528) AFTER normalizeLlmConfig has applied defaults
// to each leaf: when no leaf is well-formed, live-tiered fail-closes with "no
// leaves".
func autoGateLeafHasModelAndEndpoint(leaves []any) bool {
	for _, el := range leaves {
		leaf, ok := el.(map[string]any)
		if !ok {
			continue
		}
		if autoGateNonEmptyString(leaf, "model") == "" {
			continue
		}
		if !autoGateLeafHasEndpoint(leaf) {
			continue
		}
		return true
	}
	return false
}

// autoGateProtectedFile names one of the NEVER-COMMIT auto-gate config paths the
// gitignore doctor check probes. class is "llm" (secrets-adjacent — may carry a
// literal apiKey, eligible for the D6 credential-incident path) or "local" (the
// gitignored `.local.json` override companion convention — never secrets-adjacent).
// The COMMITTABLE base auto-gate-config.json is intentionally NOT a protected
// path: it is the optionally-committable shared base (v0.10.0 rationale + the
// seed .gitignore comment), so its presence counts toward applicability (see
// autoGateApplicabilityFiles) but it is exempt from breach detection.
type autoGateProtectedFile struct {
	rel   string // repo-relative, forward-slash path
	class string // "llm" | "local"
}

// autoGateProtectedFiles is the exhaustive set the check probes for tracked /
// un-ignored / non-portably-protected state. It is the union of the two
// gitignore-rule concerns in the seed: the secrets-adjacent LLM file (bare-name
// rule) and the local-companion convention (scoped wildcard rule). auto-gate is
// the first consumer of both, so the set is named for it; future secrets-adjacent
// repo-configs files should be added here.
var autoGateProtectedFiles = []autoGateProtectedFile{
	{rel: ".opencode/repo-configs/auto-gate-llm.json", class: "llm"},
	{rel: ".opencode/repo-configs/auto-gate-config.local.json", class: "local"},
	{rel: ".opencode/repo-configs/auto-gate-llm.local.json", class: "llm"},
}

// autoGateApplicabilityFiles is the broader set whose PRESENCE triggers the
// check even when the overlay is unselected (mirrors checkAutoGateConfig's
// anyPresent trigger). It includes the COMMITTABLE base auto-gate-config.json
// (which is NOT a protected path — its presence flips the check on, but it is
// never itself a breach). User-level configs under <userConfigDir>/vh-agent-harness/
// are deliberately out of scope: they are not in the repo and cannot be staged.
var autoGateApplicabilityFiles = []string{
	".opencode/repo-configs/auto-gate-config.json",
	".opencode/repo-configs/auto-gate-config.local.json",
	".opencode/repo-configs/auto-gate-llm.json",
	".opencode/repo-configs/auto-gate-llm.local.json",
}

// checkAutoGateGitignored is the 9th doctor check. It closes the adopter
// `.gitignore`/doctor gap around the two auto-gate file classes the dogfood repo
// carries but no adopter gets automatically: the secrets-adjacent LLM config
// (auto-gate-llm.json, which can hold a literal apiKey) and the per-developer
// local-companion convention (*.local.json). The seed .gitignore covers them, but
// .gitignore is project_owned (seeded on greenfield, PRESERVED on update), so an
// adopter that installed before the seed fix — or hand-edited .gitignore — can
// silently commit a never-commit file or, worse, a tracked LLM credential.
//
// APPLICABILITY (D1): non-SKIP when (overlay selected) OR (any relevant config
// file exists). Otherwise SKIP — the same inert-unless-present discipline as
// checkAutoGateConfig (v0.7.0), so core-only and non-overlay repos are silent.
// Overlay-presence is detected via activeOverlays(target) — the same signal the
// shape check uses (there is no separate plugin-presence probe), which is the
// most consistent choice and avoids a second detection path.
//
// THREE STATE CLASSES:
//   - readiness / portability → WARN (D2 overlay-in-use + no rule yet;
//     D5 protected only via a non-portable global core.excludesFile);
//   - active never-commit breach → FAIL (D3 file present + NOT ignored;
//     D4 file TRACKED by git even though an ignore rule now matches);
//   - credential incident → FAIL + rotate (D6 tracked llm file with a non-empty
//     literal apiKey).
//
// Effective git behavior (not textual line presence) determines protection, so
// the check shells to `git check-ignore -v` (authoritative resolver). Tracked
// state is tested SEPARATELY via `git ls-files --error-unmatch` because an ignore
// rule does NOT untrack an already-added file. SKIP mirrors checkRuntimeStateGitignored
// when git is absent, the target is not a work tree, or an exit code is
// indeterminate (never guess). WARN never blocks; FAIL can.
//
// D5 provenance: `git check-ignore -v` names the source file that contributed the
// match. A repo-relative .gitignore is portable (shared via checkout); an absolute
// path (global core.excludesFile) or .git/info/exclude (per-repo, not shared) is
// non-portable. When attribution is empty/unrecognized the source is treated as
// portable to avoid mislabeling (D5: SKIP-that-sub-classification over a false
// claim).
//
// D6 SAFETY: the literal-key detector reads ONLY enough to distinguish a
// non-empty literal apiKey from an apiKeyEnv-backed config. It returns a BOOLEAN
// ONLY — the key value is never stored in a string that reaches any output, never
// logged, never serialized, never interpolated into an error/detail string. If
// reading fails the detector returns false (the tracked-state FAIL under D4 still
// applies; only the rotate guidance is dropped). Output is restricted to the
// finding + remediation text.
//
// RESIDUALS the harness CANNOT autonomously close (stated honestly in docs):
//   - P10: external CI artifact collectors may ignore .gitignore (require a
//     `vh-agent-harness doctor` pre-stage/pre-package CI gate — D7);
//   - P12: an already-disclosed credential cannot be un-leaked by any ignore rule
//     (rotation + possible history rewrite is an owner incident action).
func checkAutoGateGitignored(target string) checkResult {
	const name = "auto-gate-ignore"

	// 1. Applicability (D1).
	selected := slices.Contains(activeOverlays(target), autoGateOverlayName)
	anyPresent := false
	for _, rel := range autoGateApplicabilityFiles {
		if isRegularFile(filepath.Join(target, filepath.FromSlash(rel))) {
			anyPresent = true
			break
		}
	}
	if !selected && !anyPresent {
		return checkResult{name: name, tier: tierSkip,
			detail: "overlay not selected; no auto-gate config files present"}
	}

	// 2. Git availability + work-tree (mirror checkRuntimeStateGitignored).
	if _, err := exec.LookPath("git"); err != nil {
		return checkResult{name: name, tier: tierSkip, detail: "git not on PATH"}
	}
	wt, err := exec.Command("git", "-C", target, "rev-parse", "--is-inside-work-tree").Output()
	if err != nil || strings.TrimSpace(string(wt)) != "true" {
		return checkResult{name: name, tier: tierSkip, detail: "not a git work tree"}
	}

	// 3. Probe each never-commit protected path.
	var fails, warns []string
	for _, pf := range autoGateProtectedFiles {
		abs := filepath.Join(target, filepath.FromSlash(pf.rel))
		exists := isRegularFile(abs)

		// 3a. Tracked state (D4/D6): a separate test because an ignore rule does
		//     NOT untrack an already-added file.
		tracked, indet := gitTracked(target, pf.rel)
		if indet {
			return checkResult{name: name, tier: tierSkip,
				detail: fmt.Sprintf("git ls-files indeterminate for %s", pf.rel)}
		}
		if tracked {
			if pf.class == "llm" && autoGateLlmHasLiteralKey(abs) {
				// D6 credential incident: tracked llm file carrying a non-empty
				// literal apiKey. The detector returned a boolean only; the key
				// value is not in this message and is never emitted anywhere.
				fails = append(fails, fmt.Sprintf(
					"%s: TRACKED and carries a non-empty literal apiKey — rotate/revoke the credential now; adding a .gitignore rule does NOT fix prior exposure (D6)", pf.rel))
			} else {
				// D4: tracked but no literal key (or a non-llm local file). An
				// ignore rule does NOT untrack; the file must leave the index.
				fails = append(fails, fmt.Sprintf(
					"%s: TRACKED by git — a .gitignore rule does NOT untrack an already-added file; remove from the index (git rm --cached %s) and commit (D4)", pf.rel, pf.rel))
			}
			continue
		}

		// 3b. Ignore state (D3/D2/D5): effective git behavior + source attribution.
		ignored, src, indet := gitCheckIgnoreVerbose(target, pf.rel)
		if indet {
			return checkResult{name: name, tier: tierSkip,
				detail: fmt.Sprintf("git check-ignore indeterminate for %s", pf.rel)}
		}
		if !ignored {
			if exists {
				// D3 active never-commit breach: on disk and would be staged.
				fails = append(fails, fmt.Sprintf(
					"%s: present and NOT gitignored — would be staged on the next git add; add a .gitignore rule (D3)", pf.rel))
			} else {
				// D2 readiness nudge: overlay in use, no file yet, but no rule.
				// Not a secret incident — nothing is on disk to expose.
				warns = append(warns, fmt.Sprintf(
					"%s: no .gitignore rule yet (auto-gate in use) — add protection before creating the file (D2)", pf.rel))
			}
			continue
		}
		// Ignored — but is the protection portable (shared via checkout)?
		if !portableIgnoreSource(src) {
			warns = append(warns, fmt.Sprintf(
				"%s: ignored only via non-portable source (%s) — not shared with teammates/CI; add a repo .gitignore rule (D5)", pf.rel, src))
		}
	}

	// 4. Aggregate: any FAIL → tierFail; else any WARN → tierWarn; else PASS.
	sort.Strings(fails)
	sort.Strings(warns)
	switch {
	case len(fails) > 0:
		return checkResult{name: name, tier: tierFail, detail: strings.Join(fails, "; ")}
	case len(warns) > 0:
		return checkResult{name: name, tier: tierWarn, detail: strings.Join(warns, "; ")}
	default:
		return checkResult{name: name, tier: tierPass,
			detail: fmt.Sprintf("%d never-commit auto-gate path(s) portably protected", len(autoGateProtectedFiles))}
	}
}

// gitTracked reports whether rel is tracked by git (present in the index).
// Uses `git ls-files --error-unmatch`, which exits 0 when the path is tracked
// and 1 when it is not. Any other exit code is indeterminate → the caller SKIPs
// rather than guessing (an ignore rule does NOT untrack, so this is tested
// separately from ignore state — D4).
func gitTracked(target, rel string) (tracked, indeterminate bool) {
	err := exec.Command("git", "-C", target, "ls-files", "--error-unmatch", rel).Run()
	if err == nil {
		return true, false
	}
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
		return false, false
	}
	return false, true
}

// gitCheckIgnoreVerbose reports whether rel is effectively ignored by git and,
// when it is, the source file that contributed the match (for D5 portability
// attribution). Uses `git check-ignore -v`, which exits 0 + prints
// "<source>:<linenum>:<pattern>\t<path>" when ignored, and 1 when not. Any other
// exit code is indeterminate → the caller SKIPs. Mirrors checkRuntimeStateGitignored's
// exit-code discipline but with -v (verbose source) instead of -q (quiet).
func gitCheckIgnoreVerbose(target, rel string) (ignored bool, source string, indeterminate bool) {
	out, err := exec.Command("git", "-C", target, "check-ignore", "-v", rel).Output()
	if err == nil {
		return true, parseIgnoreSource(string(out)), false
	}
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
		return false, "", false
	}
	return false, "", true
}

// parseIgnoreSource extracts the ignore-source file path from the first line of
// `git check-ignore -v` output. The verbose line format is
//
//	"<source>:<linenum>:<pattern>\t<path>"
//
// where <source> is the file that contributed the match: a repo-relative path
// (.gitignore), the per-repo ".git/info/exclude", or an absolute path (a global
// core.excludesFile). Returns "" when the format is unrecognized (the caller
// treats that as portable to avoid mislabeling — D5).
func parseIgnoreSource(s string) string {
	line := s
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		line = s[:i]
	}
	if i := strings.IndexByte(line, ':'); i >= 0 {
		return line[:i]
	}
	return ""
}

// portableIgnoreSource reports whether an ignore match from `source` is PORTABLE
// (shared with teammates/CI via checkout). Non-portable sources are an absolute
// path (a global core.excludesFile, possibly tilde-expanded) or the per-repo
// ".git/info/exclude" (local to this clone, not shared). A repo-relative
// .gitignore is portable. An empty/unrecognized source is treated as portable to
// avoid mislabeling a real repo rule as non-portable (D5: SKIP-that-sub-class
// over a false claim).
func portableIgnoreSource(source string) bool {
	if source == "" {
		return true
	}
	if source == ".git/info/exclude" {
		return false
	}
	if strings.HasPrefix(source, "/") || strings.HasPrefix(source, "~") {
		return false // absolute / global core.excludesFile
	}
	return true // repo-relative .gitignore or similar
}

// autoGateLlmHasLiteralKey reports whether an auto-gate LLM config file carries a
// non-empty literal apiKey (the literal-preferred form that puts the key VALUE on
// disk). It checks BOTH the top-level apiKey AND, for the live-tiered shape, each
// leaf in leaves[] (each leaf is a full leaf-config object that may carry its own
// literal apiKey). D6 SAFETY: this reads ONLY enough to distinguish a non-empty
// literal apiKey from an apiKeyEnv-backed config. The boolean return is the ONLY
// thing that escapes this function — the key value is never stored in a string
// that reaches any output, never logged, never serialized, never interpolated into
// an error or detail string. On ANY read/parse error it returns false (the
// tracked-state FAIL under D4 still applies via the caller; only the rotate
// guidance is dropped). If this guarantee could not be upheld, the correct action
// would be to delete this helper and FAIL generically under D4 instead.
func autoGateLlmHasLiteralKey(path string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return false
	}
	// Top-level literal apiKey (live mode, literal-preferred form).
	if hasNonEmptyLiteralKey(doc) {
		return true
	}
	// live-tiered: each leaf in leaves[] is a full leaf-config object that may
	// itself carry a literal apiKey. A non-empty literal key on ANY leaf is a
	// literal key on disk — the D6 rotate/revoke guidance applies to the file.
	if leaves, ok := doc["leaves"].([]any); ok {
		for _, leaf := range leaves {
			if l, ok := leaf.(map[string]any); ok {
				if hasNonEmptyLiteralKey(l) {
					return true
				}
			}
		}
	}
	return false
}

// hasNonEmptyLiteralKey reports whether node carries a non-empty literal apiKey
// string. D6 SAFETY: the value is bound to the local s and used ONLY in the != ""
// boolean comparison — it never escapes, is never logged, serialized, or
// interpolated. A missing or non-string apiKey yields false.
func hasNonEmptyLiteralKey(node map[string]any) bool {
	v, ok := node["apiKey"]
	if !ok {
		return false
	}
	s, ok := v.(string) // value bound only to this local; discarded with the bool
	return ok && s != ""
}
