package schema

import (
	"os"
	"strings"
	"testing"
)

func TestComplexityPolicyValidate(t *testing.T) {
	good := []byte(`version: 1
enabled: true
defaults:
  event_file_lines: 350
  snapshot_file_lines: 500
per_language:
  ".go": {}
  ".js":
    event_file_lines: 400
exclude:
  event_paths:
    - "tmp/**"
  snapshot_paths:
    - ".opencode/**"
  snapshot_suffixes:
    - "_test.go"
doctor:
  max_candidates: 10
recurrence:
  enabled: false
`)
	if errs := (ComplexityPolicy{}).Validate(good); len(errs) != 0 {
		t.Fatalf("good complexity-policy: expected no errors, got %+v", errs)
	}

	// Bad: wrong version, zero thresholds, bad per_language override, zero
	// max_candidates, and a stray top-level key.
	bad := []byte(`version: 2
enabled: true
defaults:
  event_file_lines: 0
  snapshot_file_lines: -5
per_language:
  ".go":
    event_file_lines: 0
rogue_key: 1
doctor:
  max_candidates: 0
`)
	errs := (ComplexityPolicy{}).Validate(bad)
	fields := map[string]bool{}
	for _, e := range errs {
		fields[e.Field] = true
	}
	for _, want := range []string{
		"version",
		"defaults.event_file_lines",
		"defaults.snapshot_file_lines",
		`per_language[".go"].event_file_lines`,
		"doctor.max_candidates",
		"rogue_key",
	} {
		if !fields[want] {
			t.Fatalf("missing expected error field %q in %+v", want, errs)
		}
	}
}

func TestComplexityPolicyReconcile(t *testing.T) {
	platformDefault := []byte(`version: 1
enabled: true
defaults:
  event_file_lines: 350
  snapshot_file_lines: 500
per_language:
  ".go": {}
  ".js": {}
exclude:
  event_paths:
    - "tmp/**"
  snapshot_paths:
    - ".opencode/**"
  snapshot_suffixes:
    - "_test.go"
doctor:
  max_candidates: 10
recurrence:
  enabled: false
`)

	t.Run("noop when identical", func(t *testing.T) {
		res, err := (ComplexityPolicy{}).Reconcile(platformDefault, platformDefault)
		if err != nil {
			t.Fatalf("reconcile errored: %v", err)
		}
		if res.Outcome != OutcomeNoop {
			t.Fatalf("identical: expected Noop, got %s", res.Outcome)
		}
	})

	t.Run("apply merges per_language override + adds exclusion", func(t *testing.T) {
		project := []byte(`version: 1
enabled: false
defaults:
  event_file_lines: 350
  snapshot_file_lines: 600
per_language:
  ".go":
    snapshot_file_lines: 800
  ".py": {}
exclude:
  event_paths:
    - "logs/**"
  snapshot_paths:
    - ".opencode/**"
  snapshot_suffixes:
    - "_test.go"
doctor:
  max_candidates: 5
recurrence:
  enabled: true
`)
		res, err := (ComplexityPolicy{}).Reconcile(project, platformDefault)
		if err != nil {
			t.Fatalf("reconcile errored: %v", err)
		}
		if res.Outcome != OutcomeApply {
			t.Fatalf("expected Apply, got %s", res.Outcome)
		}
		merged := string(res.Merged)
		// project overrides retained
		if !strings.Contains(merged, "snapshot_file_lines: 600") {
			t.Fatalf("merged missing project defaults.snapshot_file_lines=600:\n%s", merged)
		}
		// new platform key (.js) merged in
		if !strings.Contains(merged, ".js: {}") {
			t.Fatalf("merged missing platform per_language .js:\n%s", merged)
		}
		// project-added exclusion retained + platform exclusion retained
		if !strings.Contains(merged, "logs/**") {
			t.Fatalf("merged missing project event_paths logs/**:\n%s", merged)
		}
		if !strings.Contains(merged, "tmp/**") {
			t.Fatalf("merged missing platform event_paths tmp/**:\n%s", merged)
		}
		// re-validating the merged output must be clean
		if errs := (ComplexityPolicy{}).Validate(res.Merged); len(errs) != 0 {
			t.Fatalf("merged output is invalid: %+v", errs)
		}
	})

	t.Run("absent project seeds from default", func(t *testing.T) {
		res, err := (ComplexityPolicy{}).Reconcile(nil, platformDefault)
		if err != nil {
			t.Fatalf("reconcile errored: %v", err)
		}
		if res.Outcome != OutcomeApply {
			t.Fatalf("absent project: expected Apply (seed), got %s", res.Outcome)
		}
	})
}

func TestComplexityDispositionsValidate_BlankSeed(t *testing.T) {
	blank := []byte("version: 1\ndispositions: []\n")
	if errs := (ComplexityDispositions{}).Validate(blank); len(errs) != 0 {
		t.Fatalf("blank seed: expected no errors, got %+v", errs)
	}
}

func TestComplexityDispositionsValidate_AcceptCohesive(t *testing.T) {
	good := []byte(`version: 1
dispositions:
  - disposition_id: D-001
    logical_artifact: "internal/cli/doctor.go"
    paths:
      - "internal/cli/doctor.go"
    decision: accept-as-cohesive
    signal:
      metric_kind: file_loc
      observations:
        - path: "internal/cli/doctor.go"
    accept_rationale:
      responsibility: "doctor entrypoint"
      organizing_spine: "named-check pipeline"
      cohesion_evidence: "all checks share runDoctor"
      internal_boundaries: "per-check helpers"
      extraction_tradeoff: "high coupling cost"
      verification_seams: "seam_cli_test.go"
      reconsider_trigger: "exceeds 3000 lines"
`)
	if errs := (ComplexityDispositions{}).Validate(good); len(errs) != 0 {
		t.Fatalf("good accept-as-cohesive: expected no errors, got %+v", errs)
	}
}

func TestComplexityDispositionsValidate_SplitDefer(t *testing.T) {
	good := []byte(`version: 1
dispositions:
  - disposition_id: D-002
    logical_artifact: "state-lib.js"
    paths:
      - "templates/core/.opencode/scripts/state-lib.js"
    decision: split-defer
    signal:
      metric_kind: file_loc
      observations:
        - path: "templates/core/.opencode/scripts/state-lib.js"
    defer_link:
      task_id: "P2-COMPLEX-001"
      target_boundary: "state module"
      trigger: "next touch of state-lib.js"
      validation_plan: "snapshot stays green"
`)
	if errs := (ComplexityDispositions{}).Validate(good); len(errs) != 0 {
		t.Fatalf("good split-defer: expected no errors, got %+v", errs)
	}
}

func TestComplexityDispositionsValidate_StructuralErrors(t *testing.T) {
	// Missing rationale fields, observation path not in paths, dup disposition_id,
	// invalid decision, metric_kind, and a stray top-level key.
	bad := []byte(`version: 1
rogue: 1
dispositions:
  - disposition_id: D-001
    logical_artifact: ""
    paths: []
    decision: maybe
    signal:
      metric_kind: cyclomatic
      observations:
        - path: "not/in/paths.go"
    accept_rationale:
      responsibility: ""
  - disposition_id: D-001
    logical_artifact: "dup"
    paths: ["a.go"]
    decision: accept-as-cohesive
    signal:
      metric_kind: file_loc
      observations:
        - path: "a.go"
    accept_rationale:
      responsibility: r
      organizing_spine: r
      cohesion_evidence: r
      internal_boundaries: r
      extraction_tradeoff: r
      verification_seams: r
      reconsider_trigger: r
`)
	errs := (ComplexityDispositions{}).Validate(bad)
	fields := map[string]bool{}
	for _, e := range errs {
		fields[e.Field] = true
	}
	for _, want := range []string{
		"rogue",
		"dispositions[0].logical_artifact",
		"dispositions[0].paths",
		"dispositions[0].decision",
		"dispositions[0].signal.metric_kind",
		"dispositions[0].signal.observations[0].path",
		// NOTE: disposition[0] has invalid decision "maybe", so neither
		// accept-as-cohesive nor split-defer branch runs — accept_rationale
		// fields are NOT validated when the decision is unrecognized. The
		// cross-field rationale rules are covered in
		// TestComplexityDispositionsValidate_CrossFieldRules with a VALID
		// decision so the branch actually executes.
		"dispositions[1].disposition_id", // duplicate
	} {
		if !fields[want] {
			t.Fatalf("missing expected error field %q in %+v", want, errs)
		}
	}
}

func TestComplexityDispositionsValidate_CrossFieldRules(t *testing.T) {
	// accept-as-cohesive with a defer_link present -> error.
	bad := []byte(`version: 1
dispositions:
  - disposition_id: D-003
    logical_artifact: "x"
    paths: ["x.go"]
    decision: accept-as-cohesive
    signal:
      metric_kind: file_loc
      observations:
        - path: "x.go"
    accept_rationale:
      responsibility: r
      organizing_spine: r
      cohesion_evidence: r
      internal_boundaries: r
      extraction_tradeoff: r
      verification_seams: r
      reconsider_trigger: r
    defer_link:
      task_id: "T"
      target_boundary: "b"
      trigger: "t"
      validation_plan: "v"
`)
	errs := (ComplexityDispositions{}).Validate(bad)
	found := false
	for _, e := range errs {
		if e.Field == "dispositions[0].defer_link" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected defer_link error for accept-as-cohesive, got %+v", errs)
	}

	// split-defer with accept_rationale present -> error.
	bad2 := []byte(`version: 1
dispositions:
  - disposition_id: D-004
    logical_artifact: "y"
    paths: ["y.go"]
    decision: split-defer
    signal:
      metric_kind: file_loc
      observations:
        - path: "y.go"
    accept_rationale:
      responsibility: r
    defer_link:
      task_id: "T"
      target_boundary: "b"
      trigger: "t"
      validation_plan: "v"
`)
	errs = (ComplexityDispositions{}).Validate(bad2)
	found = false
	for _, e := range errs {
		if e.Field == "dispositions[0].accept_rationale" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected accept_rationale error for split-defer, got %+v", errs)
	}
}

func TestComplexityDispositionsReconcile_SeedOnly(t *testing.T) {
	platformDefault := []byte("version: 1\ndispositions: []\n")
	// Absent -> seed.
	res, err := (ComplexityDispositions{}).Reconcile(nil, platformDefault)
	if err != nil {
		t.Fatalf("reconcile errored: %v", err)
	}
	if res.Outcome != OutcomeApply {
		t.Fatalf("absent: expected Apply (seed), got %s", res.Outcome)
	}
	// Present -> Noop (project_owned).
	res2, err := (ComplexityDispositions{}).Reconcile(platformDefault, platformDefault)
	if err != nil {
		t.Fatalf("reconcile errored: %v", err)
	}
	if res2.Outcome != OutcomeNoop {
		t.Fatalf("present: expected Noop, got %s", res2.Outcome)
	}
}

// documentedDispositionsGuide is the shipped coordination guide that publishes
// the complexity-dispositions examples. The test reads the TEMPLATE copy: those
// are the bytes adopters receive, and the guide is never rendered differently
// for the examples.
const documentedDispositionsGuide = "../../templates/core/docs/coordination/README.md"

// extractFencedExample returns the body of the first fenced ```yaml block that
// follows marker in doc. It fails the test when the marker or the fence is
// missing, so a renamed marker cannot silently turn the example check into a
// no-op.
func extractFencedExample(t *testing.T, doc, marker string) string {
	t.Helper()
	at := strings.Index(doc, marker)
	if at < 0 {
		t.Fatalf("marker %q not found in the guide", marker)
	}
	rest := doc[at+len(marker):]
	const open = "```yaml\n"
	start := strings.Index(rest, open)
	if start < 0 {
		t.Fatalf("no ```yaml fence after marker %q", marker)
	}
	body := rest[start+len(open):]
	end := strings.Index(body, "\n```")
	if end < 0 {
		t.Fatalf("unterminated fence after marker %q", marker)
	}
	return body[:end+1]
}

// The guide publishes both disposition variants as complete files. Each must
// load through the schema loader without errors: a documented example the
// loader rejects would teach the wrong shape.
func TestComplexityDispositionsValidate_DocumentedExamples(t *testing.T) {
	raw, err := os.ReadFile(documentedDispositionsGuide)
	if err != nil {
		t.Fatalf("read guide: %v", err)
	}
	for _, tc := range []struct{ marker, decision string }{
		{"<!-- example: complexity-dispositions accept-as-cohesive -->", "accept-as-cohesive"},
		{"<!-- example: complexity-dispositions split-defer -->", "split-defer"},
	} {
		t.Run(tc.decision, func(t *testing.T) {
			block := extractFencedExample(t, string(raw), tc.marker)
			if !strings.Contains(block, "decision: "+tc.decision+"\n") {
				t.Fatalf("example after %q does not carry decision %q:\n%s", tc.marker, tc.decision, block)
			}
			if errs := (ComplexityDispositions{}).Validate([]byte(block)); len(errs) != 0 {
				t.Fatalf("documented %s example rejected: %+v", tc.decision, errs)
			}
		})
	}
}

// Pins the key handling the guide documents: an unknown TOP-LEVEL key is
// rejected and named; an unknown key nested inside an entry is ignored
// silently, so a misspelled nested field surfaces only as the required field
// it stood for going missing. Validation behaviour itself is not changed here.
func TestComplexityDispositionsValidate_DocumentedKeyHandling(t *testing.T) {
	cohesive := func(responsibilityKey, extra string) string {
		return `version: 1
dispositions:
  - disposition_id: D-001
    logical_artifact: "a"
    paths: ["a.go"]
    decision: accept-as-cohesive
` + extra + `    signal:
      metric_kind: file_loc
      observations:
        - path: "a.go"
    accept_rationale:
      ` + responsibilityKey + `: r
      organizing_spine: r
      cohesion_evidence: r
      internal_boundaries: r
      extraction_tradeoff: r
      verification_seams: r
      reconsider_trigger: r
`
	}

	t.Run("unknown top-level key is rejected and named", func(t *testing.T) {
		errs := (ComplexityDispositions{}).Validate([]byte("version: 1\nrogue: 1\ndispositions: []\n"))
		if len(errs) != 1 || errs[0].Field != "rogue" {
			t.Fatalf("expected exactly one error on field \"rogue\", got %+v", errs)
		}
	})

	t.Run("unknown nested key is ignored", func(t *testing.T) {
		errs := (ComplexityDispositions{}).Validate([]byte(cohesive("responsibility", "    unknown_note: ignored\n")))
		if len(errs) != 0 {
			t.Fatalf("a nested unknown key must be ignored, got %+v", errs)
		}
	})

	t.Run("misspelled nested required field fails as required", func(t *testing.T) {
		errs := (ComplexityDispositions{}).Validate([]byte(cohesive("responsibilit", "")))
		if len(errs) != 1 || errs[0].Field != "dispositions[0].accept_rationale.responsibility" ||
			errs[0].Message != "is required (non-empty)" {
			t.Fatalf("expected the real field to be reported as required, got %+v", errs)
		}
	})
}
