package cli

// doctor_behavioral_closure.go — the BEHAVIORAL-CLOSURE structural-consistency
// gate (the 14th doctor check).
//
// This is the SAFETY LAYER acting (per the authority line that governs this
// repo: "coordinator state INFORMS; safety-layer gates ACT"). It is a
// STRUCTURAL validator, not a behavioral prover: it scans durable closeout
// artifacts for the `behavioral-closure` fenced declaration token and FAILs
// only when a declaration is internally inconsistent — specifically when a
// `verdict: proven` is claimed WITHOUT a proven crux `result:`.
//
// THE TOKEN IS A DECLARATION, NOT A PROOF (docker-gold caveat). Making the
// declaration HONEST and non-droppable is the gate's entire job: a
// `verdict: proven` that cannot point at a proven crux is internally
// contradictory and is rejected. The gate does NOT, and cannot, prove the
// cited crux command actually executed end-to-end — a syntactically-consistent
// `result: proven` declares the path was exercised; proving it needs
// repo-specific live verification (the test suite, the demo run, etc.). State
// this honestly wherever the token is documented.
//
// WHY DOCTOR (and not release_gate.go / the task-closeout command): doctor is
// the seam health surface that already scans `.local/coordinator/` and durable
// markdown artifacts, including closeouts that NEVER reach a release. It
// AUDITS behavioral-closure declarations across saved artifacts and FAILs
// UNHEALTHY on inconsistent ones (FAIL → non-zero exit → blocks release G0c).
// It does NOT gate every closeout transition itself:
// saveCoordinationTaskCloseout checks the decision record (required on every
// closeout) and the opt-in rewrite-parity contract, never behavioral-closure,
// so routing an inconclusive crux to defer is an honesty
// requirement of the authoring workflow (author + reviewer); doctor is the
// later consistency audit that blocks release. release_gate.go owns RELEASE
// properties (defer-liveness against shipped migration notes), and the
// task-closeout command is prompt wording (advisory). This file is
// INDEPENDENT of release_gate.go and the claims kernel: it reads closeout
// markdown directly.
//
// THE GATE (narrow pilot):
//   - Absent token entirely            => PASS  (the pilot does NOT require every
//                                                closeout to carry one; forcing
//                                                adoption would mark every
//                                                pre-pilot closeout UNHEALTHY.
//                                                The token makes a declaration
//                                                honest, it does not force one.)
//   - verdict: proven + result: proven => PASS
//   - verdict != proven + any result   => PASS  (inconclusive/failed/abandoned
//                                                may pair with any crux result)
//   - verdict: proven + result != proven (skipped, not-demonstrable, OR absent)
//                                        => FAIL  (internally contradictory)
//   - unknown verdict/result enum      => FAIL  (fail-closed on garbage,
//                                                mirroring defer-liveness)
//   - declaration with no verdict field => FAIL  (malformed declaration)
//
// INTERACTION-REACHABILITY RECEIPT (M-x — the runtime-blindspot gate). When the
// author declares interaction_touching: true, the gate additionally enforces
// the interaction-reachability receipt is PRESENT and structurally CONSISTENT.
// This is the accepted F3/M-x enforcement (NOT advisory — it FAILs doctor):
//   - interaction_touching absent/false => no receipt checks (backward-compatible)
//   - interaction_touching: true + all six receipt fields + interaction_evidence
//     + consistent result                         => PASS (structural completeness)
//   - interaction_touching: true + missing receipt field(s) => FAIL (incomplete)
//   - interaction_touching: true + missing interaction_evidence => FAIL
//   - interaction_touching: true + interaction_evidence: mechanism +
//     result: proven                              => FAIL (mechanism cannot be
//                                                    proven; downgrade to skipped)
//   - unknown interaction_touching/interaction_evidence value => FAIL (garbage)
//
// The receipt is presence-/consistency-verified ONLY, never truth-verified —
// the SAME honesty ceiling every crux receipt already carries (author +
// reviewer, not the gate). The gate does NOT verify that the real user event
// reached the handler in the real runtime (condition 3).
//
// SCAN SURFACES (durable closeout artifacts; both roots are walked recursively):
//   - .local/coordinator/reports/**/*.md  (local closeout reports; transport)
//   - docs/checkpoints/**/*.md            (committed durable closeouts)
// Both are safe because an artifact with no token contributes no finding.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// behavioralClosureRe matches a fenced code block whose info string begins with
// "behavioral-closure" and captures the block body (the lines between the
// opening and closing fences). (?s) lets . match newlines; .*? is non-greedy so
// a block ends at its FIRST closing fence. The opening info line may carry
// trailing spaces/tabs only (a "behavioral-closures"-style different info string
// does not match because the char after the literal prefix is not [ \t] or \n).
// Deliberately a double-quoted string (the pattern contains literal backticks,
// which cannot appear inside a Go raw string literal).
var behavioralClosureRe = regexp.MustCompile("(?s)```behavioral-closure[ \\t]*\\n(.*?)\\n```")

// bcKeyRe matches a single "key: value" line inside a behavioral-closure block.
// The key is alphanumeric (dots/dashes allowed); the value is the remainder of
// the line (trimmed), so a value may itself contain colons.
var bcKeyRe = regexp.MustCompile(`^\s*([A-Za-z0-9_.-]+)\s*:\s*(.+?)\s*$`)

// bcValidVerdicts is the enum for the behavioral verdict (the overall verdict
// on the load-bearing path).
var bcValidVerdicts = map[string]bool{
	"proven":       true,
	"inconclusive": true,
	"failed":       true,
	"abandoned":    true,
}

// bcValidResults is the enum for the crux result (whether the load-bearing path
// was actually exercised end-to-end). "result" in the token IS the crux result;
// the block name scopes it unambiguously.
var bcValidResults = map[string]bool{
	"proven":           true,
	"skipped":          true,
	"not-demonstrable": true,
}

// bcInteractionReceiptFields are the six receipt fields required when the author
// declares interaction_touching: true (condition 1 of the M-x receipt). Each
// must be present and non-empty. The names use an interaction_ prefix to avoid
// collision with existing behavioral-closure fields (verifier, command, result)
// and to be self-documenting inside the block.
var bcInteractionReceiptFields = []string{
	"interaction_action",      // the literal real user gesture/input (not a programmatic stand-in)
	"interaction_target",      // the target behavior the action is meant to trigger
	"interaction_environment", // the actual runtime (real browser/device — NOT jsdom/headless)
	"interaction_verifier",    // the verifier command exercising the REAL event path
	"interaction_tree",        // the tree/revision binding (git sha)
	"interaction_outcome",     // the observed user-visible outcome (what a human would see)
}

// bcValidInteractionEvidence is the enum for the interaction_evidence field
// (condition 2 — the outcome-vs-mechanism distinction the gate enforces
// structurally via the author's own honest classification).
var bcValidInteractionEvidence = map[string]bool{
	"outcome":   true,
	"mechanism": true,
}

// behavioralClosureGrammarHelp is appended to every FAIL detail. The findings
// say WHY a declaration is inconsistent or malformed; this text says how a
// declaration is READ, so an author whose block was written in an unsupported
// shape (a JSON object, quoted keys) can tell a malformed declaration from a
// contradictory one and sees a valid example at the point of failure. It
// changes no acceptance semantics: the parser below is the only reader, and
// TestCheckBehavioralClosureFailDetailEmitsAValidExample pins that the example
// this text emits is itself accepted by that parser.
const behavioralClosureGrammarHelp = "\nHow a declaration is read: flat `key: value` lines - an unquoted single-word key, a colon, a single-line value (a trailing ` # comment` is ignored). Lines of any other shape are not read as key/value pairs: a JSON object, quoted keys (\"verdict\": ...), and nested lists are NOT supported, and a block with no readable `verdict:` line (a JSON-shaped block has none) reports `has no 'verdict:' field`; stray lines of another shape inside an otherwise valid fence are simply ignored; a folded multi-line value leaves its `>` or `|` marker as the value. One fence carries one complete crux. Declare several cruxes as several independent fences that repeat the same keys; each fence is checked on its own. Inside one fence a repeated key overwrites silently (the last value wins) - that is not a way to declare several cruxes. Valid example:\n" +
	"```behavioral-closure\nverdict: proven\npath: <load-bearing path>\nverifier: <test/command>\ncommand: <the exact command that exercises it>\nresult: proven\n```\n" +
	"Grammar, receipt fields, and the interaction-reachability receipt: docs/coordination/CLOSEOUT_TEMPLATE.md, section \"Behavioral closure\"."

// checkBehavioralClosure is the 14th doctor check. See the file-level comment
// for the full gate contract. It is READ-ONLY: it never mutates a closeout
// artifact and never shells out.
func checkBehavioralClosure(target string) checkResult {
	const name = "behavioral-closure"

	surfaces := []string{
		filepath.Join(".local", "coordinator", "reports"),
		filepath.Join("docs", "checkpoints"),
	}

	type finding struct{ source, reason string }
	var findings []finding
	mdFiles := 0

	for _, surf := range surfaces {
		root := filepath.Join(target, surf)
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			// Surface absent (common: no reports yet, no checkpoints) => skip it.
			continue
		}
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil || d.IsDir() || !strings.HasSuffix(path, ".md") {
				return nil
			}
			mdFiles++
			rel, relErr := filepath.Rel(target, path)
			if relErr != nil {
				rel = path
			}
			data, err := os.ReadFile(path)
			if err != nil {
				// Unreadable closeout artifact => fail-closed (cannot verify consistency).
				findings = append(findings, finding{rel, "unreadable closeout artifact: " + err.Error()})
				return nil
			}
			for _, reason := range analyzeBehavioralClosureBlocks(string(data)) {
				findings = append(findings, finding{rel, reason})
			}
			return nil
		})
	}

	if mdFiles == 0 {
		return checkResult{name: name, tier: tierSkip,
			detail: "no closeout/checkpoint artifacts to scan (no behavioral-closure declarations yet)"}
	}
	if len(findings) == 0 {
		return checkResult{name: name, tier: tierPass,
			detail: fmt.Sprintf("%d artifact(s) scanned; every behavioral-closure declaration is internally consistent", mdFiles)}
	}

	sort.Slice(findings, func(i, j int) bool { return findings[i].source < findings[j].source })
	var b strings.Builder
	fmt.Fprintf(&b, "%d inconsistent/malformed behavioral-closure declaration(s):", len(findings))
	for _, f := range findings {
		fmt.Fprintf(&b, "\n  - %s: %s", f.source, f.reason)
	}
	b.WriteString("\nA behavioral-closure declaration is a fenced ```behavioral-closure block. verdict: proven REQUIRES result: proven (the crux / load-bearing path exercised end-to-end); any other verdict may pair with any result. When interaction_touching: true is declared, the interaction-reachability receipt (interaction_action, interaction_target, interaction_environment, interaction_verifier, interaction_tree, interaction_outcome, interaction_evidence) MUST be present and consistent; interaction_evidence: mechanism cannot pair with result: proven (downgrade to skipped). Fix the declaration, or remove the block if it does not apply. (The token declares consistency; it does not prove the path executed.)")
	b.WriteString(behavioralClosureGrammarHelp)
	return checkResult{name: name, tier: tierFail, detail: b.String()}
}

// analyzeBehavioralClosureBlocks parses every ```behavioral-closure fenced block
// in body and returns a reason string for each block that is malformed or
// internally inconsistent. A consistent block contributes no reason. This is the
// pure parsing core, separated so tests can drive it without touching the
// filesystem.
func analyzeBehavioralClosureBlocks(body string) []string {
	blocks := behavioralClosureRe.FindAllStringSubmatch(body, -1)
	var reasons []string
	for _, m := range blocks {
		kv := parseBehavioralClosureKV(m[1])
		verdict, hasVerdict := kv["verdict"]
		result, hasResult := kv["result"]

		if !hasVerdict {
			reasons = append(reasons, "behavioral-closure block has no 'verdict:' field (a declaration must state its verdict)")
			continue
		}
		if !bcValidVerdicts[verdict] {
			reasons = append(reasons, fmt.Sprintf("unknown verdict %q (expected one of proven, inconclusive, failed, abandoned)", verdict))
			continue
		}
		if hasResult && !bcValidResults[result] {
			reasons = append(reasons, fmt.Sprintf("unknown crux result %q (expected one of proven, skipped, not-demonstrable)", result))
			continue
		}
		// Consistency gate: verdict: proven REQUIRES a proven crux result.
		// result != "proven" covers skipped, not-demonstrable, AND absent/empty.
		if verdict == "proven" && result != "proven" {
			what := result
			if !hasResult || result == "" {
				what = "(absent)"
			}
			reasons = append(reasons, fmt.Sprintf("verdict: proven but crux result is %q — a proven verdict requires result: proven (the load-bearing path must be exercised end-to-end)", what))
		}
		// Interaction-reachability receipt (M-x — the runtime-blindspot gate).
		// When the author declares interaction_touching: true, the gate enforces
		// the receipt is present and structurally consistent. Presence-/
		// consistency-based ONLY — never truth-verified (condition 3).
		reasons = append(reasons, analyzeInteractionReachability(kv, result)...)
	}
	return reasons
}

// analyzeInteractionReachability validates the interaction-reachability receipt
// when the author declares interaction_touching: true. Returns reason strings
// for any structural inconsistency; returns nil when interaction_touching is
// absent or false (backward-compatible — non-interaction cruxes are unaffected).
//
// This is the M-x enforcement surface: the behavioral-closure crux gate
// extended for interaction-touching changes. It is presence-/consistency-based
// ONLY — it checks that the six receipt fields are present (condition 1), the
// evidence classification is declared and valid (condition 2), and
// mechanism-asserting evidence is not paired with result: proven (condition 2
// downgrade). It NEVER truth-verifies whether the real user event reached the
// handler in the real runtime (condition 3 — the same honesty ceiling every
// crux receipt already carries: author + reviewer, not the gate).
func analyzeInteractionReachability(kv map[string]string, result string) []string {
	touching, hasTouching := kv["interaction_touching"]
	if !hasTouching {
		// Not declared → no interaction checks (backward-compatible).
		return nil
	}
	switch touching {
	case "true":
		// Interaction-touching → enforce receipt below.
	case "false":
		// Explicitly not interaction-touching → no receipt required.
		return nil
	default:
		return []string{fmt.Sprintf(
			"unknown interaction_touching value %q (expected true or false)", touching)}
	}

	var reasons []string

	// Condition 1: all six receipt fields must be present and non-empty.
	var missing []string
	for _, f := range bcInteractionReceiptFields {
		if v, ok := kv[f]; !ok || strings.TrimSpace(v) == "" {
			missing = append(missing, f)
		}
	}
	if len(missing) > 0 {
		reasons = append(reasons, fmt.Sprintf(
			"interaction_touching: true declared but interaction-reachability receipt is incomplete — missing field(s): %s "+
				"(condition 1 requires all six: interaction_action, interaction_target, interaction_environment, interaction_verifier, interaction_tree, interaction_outcome)",
			strings.Join(missing, ", ")))
	}

	// Condition 2: evidence classification must be declared and valid.
	evidence, hasEvidence := kv["interaction_evidence"]
	if !hasEvidence || strings.TrimSpace(evidence) == "" {
		reasons = append(reasons,
			"interaction_touching: true declared but interaction_evidence field is absent — "+
				"the author MUST classify the receipt evidence as 'outcome' or 'mechanism' (condition 2)")
	} else if !bcValidInteractionEvidence[evidence] {
		reasons = append(reasons, fmt.Sprintf(
			"unknown interaction_evidence value %q (expected 'outcome' or 'mechanism')", evidence))
	}

	// Condition 2 (downgrade): mechanism-asserting evidence cannot support
	// result: proven. An API-call-returned / flag-set / code-path-ran receipt
	// is MECHANISM, not OUTCOME; the author MUST downgrade to skipped (or
	// not-demonstrable). This is the structural enforcement of the
	// outcome-vs-mechanism rule for interaction-touching changes.
	if evidence == "mechanism" && result == "proven" {
		reasons = append(reasons,
			"interaction_evidence: mechanism but result: proven — mechanism-asserting evidence "+
				"(an API call returned / a flag was set / a code path ran) cannot support result: proven; "+
				"downgrade to skipped (condition 2)")
	}

	return reasons
}

// stripInlineComment removes a trailing inline comment from a token value: a
// '#' that is preceded by whitespace (space or tab) starts a comment to the end
// of the line, mirroring the shell/git/make convention. A '#' NOT preceded by
// whitespace (e.g. a URL fragment '#anchor' or a path 'src#tag') is part of the
// value and is preserved. This lets the shipped CLOSEOUT_TEMPLATE annotate each
// enum value inline (e.g. "verdict: proven  # proven | inconclusive | ...") and
// still pass the gate when a closeout is copied verbatim from the template —
// the producer-facing canonical example and the consumer validator stay
// consistent.
func stripInlineComment(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == '#' && i > 0 && (s[i-1] == ' ' || s[i-1] == '\t') {
			return strings.TrimSpace(s[:i])
		}
	}
	return strings.TrimSpace(s)
}

// parseBehavioralClosureKV extracts key:value pairs from a behavioral-closure
// block body. Keys are lower-cased; values are whitespace-trimmed and have any
// trailing " # ..." inline comment stripped (see stripInlineComment). Lines that
// do not match the key:value shape (blank lines, prose) are ignored.
func parseBehavioralClosureKV(raw string) map[string]string {
	kv := make(map[string]string)
	for _, line := range strings.Split(raw, "\n") {
		m := bcKeyRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		kv[strings.ToLower(strings.TrimSpace(m[1]))] = stripInlineComment(m[2])
	}
	return kv
}
