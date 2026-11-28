package corpus

import (
	"bytes"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
)

// TestCommitReviewerSeatsByteIdentical guards the load-bearing property that
// the commit-reviewer seat prompts never silently drift apart. Apart from each
// leaf's distinct `description:` frontmatter line, the embedded sources must be
// byte-identical.
//
// The seat set is DISCOVERED BY GLOB (commit-reviewer-*.md) rather than
// hardcoded, so a future fifth seat is auto-enrolled in the drift guard instead
// of silently bypassing it. This is a deliberate drift-prevention test, chosen
// over a generator (which would add maintenance machinery for rarely-changing
// files) and over a renderer change (no per-invocation payoff). If a future
// edit changes one seat without the others, this test fails and surfaces the
// divergence.
func TestCommitReviewerSeatsByteIdentical(t *testing.T) {
	// The pattern commit-reviewer-*.md matches every seat leaf
	// (commit-reviewer-{a,b,c,d}.md today, and any later seat) but NOT the
	// seat-less commit-reviewer.md dispatcher, which carries no -<seat> suffix.
	pattern := "templates/core/.opencode/agents/commit-reviewer-*.md"
	matches, err := fs.Glob(CoreFS, pattern)
	if err != nil {
		t.Fatalf("glob %s: %v", pattern, err)
	}
	if len(matches) == 0 {
		t.Fatalf("glob %s matched no seat files (embed walk regression)", pattern)
	}
	sort.Strings(matches)

	seats := make([]string, len(matches))
	stripped := make([][]byte, len(matches))
	for i, p := range matches {
		// Seat suffix = the file stem after "commit-reviewer-", e.g. "a".
		stem := strings.TrimSuffix(path.Base(p), ".md")
		seat := strings.TrimPrefix(stem, "commit-reviewer-")
		seats[i] = seat
		b, rerr := CoreFS.ReadFile(p)
		if rerr != nil {
			t.Fatalf("read %s: %v", p, rerr)
		}
		stripped[i] = stripDescriptionLine(b)
	}
	for i := 1; i < len(stripped); i++ {
		if !bytes.Equal(stripped[0], stripped[i]) {
			t.Errorf("commit-reviewer-%s drifts from commit-reviewer-%s after stripping the description: line", seats[i], seats[0])
		}
	}
}

// stripDescriptionLine drops the single frontmatter line whose first column is
// `description:`. It is anchored to line start, so indented body occurrences
// (e.g. `    - evidence.description:`) are preserved and the only stripped line
// is the seat-specific frontmatter description.
func stripDescriptionLine(b []byte) []byte {
	lines := bytes.Split(b, []byte("\n"))
	out := make([][]byte, 0, len(lines))
	for _, ln := range lines {
		if bytes.HasPrefix(ln, []byte("description:")) {
			continue
		}
		out = append(out, ln)
	}
	return bytes.Join(out, []byte("\n"))
}

// skillDescriptionSoftCap is the SOFT, forward-looking BYTE ceiling for a
// SKILL.md frontmatter `description` value (length measured with Go len, i.e.
// bytes — not runes). It is intentionally stricter than the HARD cap enforced
// at runtime by internal/schema.ValidateSkillFrontmatter
// (skillDescriptionMaxLen = 1024), which rejects malformed/absurd descriptions.
// This cap guards the more ergonomic property that descriptions stay short
// enough for the skill catalog to consume cheaply: descriptions much over ~250
// bytes bloat the catalog every agent turn.
//
// It is a regression guard, not a runtime validation. Lengths are measured in
// bytes (len(string), Go idiom) over the EMBEDDED token form (CoreFS/OverlaysFS
// carry the unrendered {{PROJECT_NAME}} tokens); byte vs rune only differs by a
// few for the multibyte em-dashes/arrows present in some descriptions and does
// not move any skill across the 250 boundary.
const skillDescriptionSoftCap = 250

// grandfatheredSkillDescriptionCap records the embedded-token byte length of
// every shipped skill whose description currently EXCEEDS skillDescriptionSoftCap.
//
// These are INTENTIONALLY grandfathered: trimming them is a separate, motivated
// decision (see desc-cap-guard card non-goals), so the soft-cap guard does NOT
// require them under 250 today. The guard instead enforces three properties:
//
//  1. a skill NOT in this map must be <= skillDescriptionSoftCap (catches a new
//     or newly-lengthened description crossing the ceiling);
//  2. a skill IN this map must not GROW beyond its recorded value (catches the
//     realistic regression — an already-long description creeping longer);
//  3. a skill IN this map whose ACTUAL length has since dropped to <= the soft
//     cap is a positive signal — its entry is now stale and must be removed so
//     the skill is thereafter held to the cap (prevents it from later regrowing
//     toward the stale, higher ceiling).
//
// An entry whose RECORDED value is <= skillDescriptionSoftCap is itself a
// failure (a stale entry that should never have shipped above the cap).
//
// Values are byte lengths over the embedded token form, re-derived by the test.
var grandfatheredSkillDescriptionCap = map[string]int{
	"think-mode":            520,
	"repo-recon":            433,
	"media-perception":      372,
	"debugging-loop":        335,
	"compaction-discipline": 328,
	"backlog":               322,
	"diagnostics-export":    306,
	"tdd-loop":              303,
	"skill-creator":         282,
	"harness-operator":      265,
	"gated-commit":          260,
}

// TestSkillDescriptionSoftCap guards the per-skill description length against
// silent growth. It reads every embedded SKILL.md from CoreFS (the curated core
// skills) and OverlaysFS (the shipped overlay-pack pilot skills), mirroring how
// TestCommitReviewerSeatsByteIdentical reads the corpus through the embed FSes.
//
// On failure it reports each offending skill with its actual length and the
// applicable ceiling, so a maintainer can either trim the description or update
// the grandfather map deliberately. The per-skill evaluation is delegated to
// evaluateSoftCap, which is also exercised directly by
// TestEvaluateSoftCapBranches.
func TestSkillDescriptionSoftCap(t *testing.T) {
	skills, err := readEmbeddedSkillFiles()
	if err != nil {
		t.Fatalf("read embedded skills: %v", err)
	}
	if len(skills) == 0 {
		t.Fatal("readEmbeddedSkillFiles returned no skills (embed walk regression)")
	}

	// Stable order for readable failure output.
	names := make([]string, 0, len(skills))
	for n := range skills {
		names = append(names, n)
	}
	sort.Strings(names)

	var failures []string
	for _, name := range names {
		desc, ok := skillDescriptionValue(skills[name])
		if !ok {
			failures = append(failures, fmt.Sprintf("%s: no frontmatter `description:` line found", name))
			continue
		}
		ceiling, grandfathered := grandfatheredSkillDescriptionCap[name]
		if f := evaluateSoftCap(name, desc, ceiling, grandfathered); f != "" {
			failures = append(failures, f)
		}
	}
	for _, f := range failures {
		t.Error(f)
	}
}

// evaluateSoftCap returns the soft-cap failure string for a single skill
// description, or "" when the description is clean. It is the factored core of
// TestSkillDescriptionSoftCap's per-skill evaluation, extracted so every switch
// branch can be exercised by TestEvaluateSoftCapBranches with synthetic
// descriptions — without mutating embedded skills.
//
// `ceiling` and `grandfathered` are the per-skill entries from
// grandfatheredSkillDescriptionCap (pass 0,false for a non-grandfathered skill).
// The failure strings are the EXACT forms TestSkillDescriptionSoftCap emits, so
// extracting this helper changes no observable test behavior.
func evaluateSoftCap(name, desc string, ceiling int, grandfathered bool) string {
	if isYAMLBlockScalarIndicator(desc) {
		// A block/fold scalar (`>-`, `|`, ...) is measured here as a short
		// indicator and would pass the cap vacuously regardless of the real
		// (indented, multi-line) description — an evasion the guard cannot
		// see. Require an inline scalar so length is always meaningful.
		return fmt.Sprintf(
			"%s: description uses a YAML block/fold scalar indicator (%q); the soft-cap guard measures inline scalars only — convert to an inline (bare or double-quoted) scalar",
			name, desc)
	}
	got := len(desc)
	switch {
	case grandfathered && ceiling <= skillDescriptionSoftCap:
		// Stale entry: the RECORDED ceiling never exceeded the cap, so the
		// grandfather record must be removed (it should never have shipped).
		return fmt.Sprintf(
			"%s: grandfathered ceiling %d <= soft cap %d; remove the stale grandfather entry (the recorded value never exceeded the cap)",
			name, ceiling, skillDescriptionSoftCap)
	case grandfathered && got <= skillDescriptionSoftCap:
		// Whittle-down positive signal: the description has since been trimmed
		// below the cap, so the exemption is no longer needed and the entry is
		// stale — remove it so the skill is held to the cap.
		return fmt.Sprintf(
			"%s: description is now %d bytes (<= soft cap %d); remove the stale grandfather entry so the skill is held to the cap",
			name, got, skillDescriptionSoftCap)
	case grandfathered:
		if got > ceiling {
			return fmt.Sprintf(
				"%s: description grew to %d bytes, exceeding its grandfathered ceiling of %d (trim it or raise the ceiling deliberately)",
				name, got, ceiling)
		}
		return ""
	default:
		if got > skillDescriptionSoftCap {
			return fmt.Sprintf(
				"%s: description is %d bytes, over the soft cap of %d (trim it, or add a deliberate grandfather entry if untrimmable)",
				name, got, skillDescriptionSoftCap)
		}
		return ""
	}
}

// readEmbeddedSkillFiles walks CoreFS and OverlaysFS for SKILL.md files and
// returns their bytes keyed by skill directory name. It mirrors the embed
// access in internal/cli/skill.go (coreSkillSources / readEmbedSkills) but
// stays self-contained in this test so the guard does not couple to CLI code.
func readEmbeddedSkillFiles() (map[string][]byte, error) {
	out := map[string][]byte{}

	coreSub, err := fs.Sub(CoreFS, CoreDir)
	if err != nil {
		return nil, fmt.Errorf("core sub: %w", err)
	}
	if err := walkSkills(coreSub, ".opencode/skills", out); err != nil {
		return nil, fmt.Errorf("core walk: %w", err)
	}

	ovlSub, err := fs.Sub(OverlaysFS, OverlaysDir)
	if err != nil {
		return nil, fmt.Errorf("overlays sub: %w", err)
	}
	// Overlay packs live one level under the overlays root
	// (<pack>/skills/<name>/SKILL.md). Walk the whole overlays sub-tree.
	if err := walkSkills(ovlSub, ".", out); err != nil {
		return nil, fmt.Errorf("overlays walk: %w", err)
	}
	return out, nil
}

// walkSkills walks fsys from root and records every SKILL.md whose path crosses
// a `skills/<name>/` directory, keyed by <name>.
func walkSkills(fsys fs.FS, root string, out map[string][]byte) error {
	return fs.WalkDir(fsys, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // a missing subtree is non-fatal
		}
		if d.IsDir() || path.Base(p) != "SKILL.md" {
			return nil
		}
		// Path shape: .../skills/<name>/SKILL.md
		if path.Base(path.Dir(path.Dir(p))) != "skills" {
			return nil
		}
		name := path.Base(path.Dir(p))
		content, rerr := fs.ReadFile(fsys, p)
		if rerr != nil {
			return rerr
		}
		out[name] = content
		return nil
	})
}

// skillDescriptionValue returns the frontmatter `description` scalar of a
// SKILL.md. It finds the FIRST line anchored at column 0 with prefix
// `description:` (the frontmatter key, which always precedes the body), then
// strips a single pair of surrounding double quotes if present (mirroring
// stripDescriptionLine's line-start anchoring). Indented body occurrences such
// as `    - evidence.description:` are never matched.
func skillDescriptionValue(b []byte) (string, bool) {
	for _, ln := range bytes.Split(b, []byte("\n")) {
		if !bytes.HasPrefix(ln, []byte("description:")) {
			continue
		}
		rest := bytes.TrimSpace(ln[len("description:"):])
		if len(rest) >= 2 && rest[0] == '"' && rest[len(rest)-1] == '"' {
			rest = rest[1 : len(rest)-1]
		}
		return string(rest), true
	}
	return "", false
}

// yamlBlockScalarIndicatorRe matches a YAML block/fold scalar introducer: a
// leading `|` (literal) or `>` (folded) followed by an optional indentation
// indicator (one or more digits — e.g. `|2`, `>10`) and an optional
// chomping/keep indicator (`-` strip or `+` keep — e.g. `>-`, `|2-`, `>1+`).
// Per the YAML 1.2 block-header grammar the two indicators may appear in EITHER
// order, so `|2-` (indent then chomp) AND `|-2` (chomp then indent) are both
// valid headers and both matched here. The whole string must be the bare
// indicator: a value with trailing body text (`"> not bare"`, `|2 body`) is NOT
// matched and is measured as an inline scalar.
//
// This subsumes the prior closed map {>, >-, >+, |, |-, |+} and ALSO recognizes
// the indentation-indicator forms (>2, |2-, |-2) the map missed.
var yamlBlockScalarIndicatorRe = regexp.MustCompile(`^[\|>](\d*[+-]?|[+-]?\d*)$`)

// isYAMLBlockScalarIndicator reports whether s is a YAML block/fold scalar
// introducer — the evasion form the inline-scalar guard cannot length-measure.
func isYAMLBlockScalarIndicator(s string) bool {
	return yamlBlockScalarIndicatorRe.MatchString(s)
}

// TestSkillDescriptionValueParser is a focused unit test for the line-level
// extraction helper, covering bare and quoted scalars and the no-match case.
func TestSkillDescriptionValueParser(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want string
		ok   bool
	}{
		{"bare", "---\nname: x\ndescription: hello world\n---\nbody\n", "hello world", true},
		{"quoted", "---\ndescription: \"hello, world\"\n---\n", "hello, world", true},
		{"empty_quoted", "description: \"\"", "", true},
		{"indented_body_ignored", "---\ndescription: top\n---\n    description: indented\n", "top", true},
		{"missing", "---\nname: x\n---\n", "", false},
		{"trailing_spaces_trimmed", "description:   pad   ", "pad", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := skillDescriptionValue([]byte(tc.in))
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v", ok, tc.ok)
			}
			if ok && got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// TestYAMLBlockScalarIndicatorDetection covers the closed set of block/fold
// scalar introducers — including the indentation-indicator forms (>2, |2-) the
// prior exact-map missed — and confirms ordinary description text is not
// mis-flagged.
func TestYAMLBlockScalarIndicatorDetection(t *testing.T) {
	for _, indicator := range []string{">", ">-", ">+", "|", "|-", "|+", "|2", ">2-", "|-1", "|10+", ">1+", "|-2", ">-10"} {
		if !isYAMLBlockScalarIndicator(indicator) {
			t.Errorf("expected %q to be detected as a block scalar indicator", indicator)
		}
	}
	for _, text := range []string{"hello world", "", "- leading dash body", "pipe|in middle", "\"quoted\"", "> not bare (has trailing text)", "|2 body", ">+ trailing"} {
		if isYAMLBlockScalarIndicator(text) {
			t.Errorf("did not expect %q to be flagged as a block scalar indicator", text)
		}
	}
}

// TestEvaluateSoftCapBranches is the committed synthetic-failure table test for
// the soft-cap guard. It feeds synthetic descriptions (one per switch branch)
// through evaluateSoftCap and asserts each failure branch fires (and the clean
// branches stay quiet), without mutating embedded skills. This durably captures
// the crux the operator originally demonstrated manually (inject 248->285 bytes
// -> FAILURE -> revert): every branch now has a committed positive control.
func TestEvaluateSoftCapBranches(t *testing.T) {
	overCap := strings.Repeat("x", skillDescriptionSoftCap+1) // 251 bytes
	underCap := strings.Repeat("x", 100)                      // 100 bytes
	for _, tc := range []struct {
		name          string
		desc          string
		ceiling       int
		grandfathered bool
		wantFail      bool
		wantContains  string
	}{
		{"clean_not_grandfathered", underCap, 0, false, false, ""},
		{"clean_grandfathered_within_ceiling", strings.Repeat("x", skillDescriptionSoftCap+10), skillDescriptionSoftCap + 50, true, false, ""},
		{"over_cap_default_branch", overCap, 0, false, true, "over the soft cap"},
		{"over_grandfathered_ceiling", strings.Repeat("x", skillDescriptionSoftCap+30), skillDescriptionSoftCap + 20, true, true, "exceeding its grandfathered ceiling"},
		{"grandfathered_stale_whittled_down", underCap, skillDescriptionSoftCap + 50, true, true, "held to the cap"},
		{"grandfathered_stale_recorded_below_cap", underCap, skillDescriptionSoftCap - 50, true, true, "never exceeded the cap"},
		{"block_scalar_indicator_basic", "|", 0, false, true, "block/fold scalar indicator"},
		{"block_scalar_indent_indicator", "|2-", 0, false, true, "block/fold scalar indicator"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := evaluateSoftCap("synthetic-skill", tc.desc, tc.ceiling, tc.grandfathered)
			if tc.wantFail && got == "" {
				t.Fatalf("expected a failure for %s, got clean", tc.name)
			}
			if !tc.wantFail && got != "" {
				t.Fatalf("expected clean for %s, got failure: %s", tc.name, got)
			}
			if tc.wantFail && tc.wantContains != "" && !strings.Contains(got, tc.wantContains) {
				t.Errorf("failure %q does not contain expected substring %q", got, tc.wantContains)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Embedded-corpus hygiene (verification only).
// ---------------------------------------------------------------------------

// corpus.go embeds its trees with the `all:` prefix because the corpora carry
// dot-directories (.opencode/, .local/) that the default embed walker skips.
// The same prefix also sweeps underscore-prefixed paths and Python bytecode
// caches (__pycache__/*.pyc, *.pyo) that git ignores in a working tree, so a
// binary built from a dirty checkout would ship them as managed output.
// `all:` has to stay, so the hazard is bounded HERE instead: the tests below
// reject those artifact classes during verification. They consult no git-ignore
// rule — the classifier is a closed rule set, so gitignore drift can neither
// widen nor narrow it.

// corpusHygieneRoots pairs every embedded filesystem the hygiene walker covers
// with its declared templates/... root (the constants in corpus.go).
//
// ExamplesFS (templates/examples) is DELIBERATELY EXCLUDED, and that is an
// acknowledged COVERAGE HOLE, not a claim that the examples tree is clean: at
// the time of writing it carries the underscore-prefixed example directory
// templates/examples/.vh-agent-harness/overlays/_pack-skeleton, which the
// underscore rule below would reject. Covering it needs its own reviewed
// decision (a rule change or a reviewed exact exception), not a silent edit.
var corpusHygieneRoots = []struct {
	name string
	fsys fs.FS
	root string
}{
	{"CoreFS", CoreFS, CoreDir},
	{"OverlaysFS", OverlaysFS, OverlaysDir},
	{"InstallFS", InstallFS, InstallDir},
	{"OverlaySkeletonFS", OverlaySkeletonFS, OverlaySkeletonDir},
	{"DocsFS", DocsFS, DocsDir},
	{"SysPromptsFS", SysPromptsFS, SysPromptsDir},
	{"MigrationsFS", MigrationsFS, MigrationsDir},
}

// corpusArtifactExceptions is the EXACT-PATH exception table of the hygiene
// walker: key = one file's path exactly as walked in the embedded filesystem
// (the root-prefixed templates/... path, e.g.
// "templates/core/.opencode/scripts/_keep/x.pyc"), value = the reviewed reason
// that path is legitimate.
//
// It is INTENTIONALLY EMPTY. An entry exempts exactly one file in one root:
// there is no glob, prefix, basename or subtree matching, so an entry naming a
// directory exempts nothing beneath it. Add an entry only for an evidenced
// legitimate path that a review accepted, never to silence a scratch artifact,
// and remove it once the path is gone: an entry no covered root hits is
// reported as stale and fails the test.
var corpusArtifactExceptions = map[string]string{}

// corpusBytecodeSuffixes are the Python bytecode file suffixes the walker
// rejects wherever they appear in a covered root.
var corpusBytecodeSuffixes = []string{".pyc", ".pyo"}

// corpusHygieneRemediation closes the real-root failure message with the fix
// its owner must apply. The test itself removes nothing.
const corpusHygieneRemediation = "remediation: move or remove the owner-confirmed scratch from the source tree, rebuild the binary, and rerun. " +
	"Never remove the `all:` prefix from the embed directives in corpus.go (it is what embeds the dot-directories), " +
	"and never delete another session's files from an agent session: confirm with the owner that a path is scratch first."

// corpusHygieneViolation is one rejected file.
type corpusHygieneViolation struct {
	fsys   string // embedded filesystem name, for the diagnostic
	path   string // exact embedded path (root-prefixed)
	reason string // the rule(s) it violates, joined with "; "
}

// corpusHygieneScan is the result of walking one root.
type corpusHygieneScan struct {
	files int // files walked (guards against a vacuous pass)
	found []corpusHygieneViolation
	exhit []string // exception keys this root hit
}

// TestEmbeddedCorpus_NoIgnoredArtifacts rejects the artifact classes that
// `all:` embeds but a working tree ignores: underscore-prefixed path
// components and Python bytecode, in every root of corpusHygieneRoots.
//
// ACCEPTANCE (deliberately narrow — verification only): this test rejects
// during `go test`. It does NOT filter rendering, does NOT change doctor
// enumeration, does NOT prevent an unchecked build, and does NOT guarantee
// that ignored artifacts cannot enter a binary. A file planted after the test
// binary was compiled proves nothing about embed-time inclusion, which is why
// the red control for this test runs in a scratch copy of the tree.
//
// The failure message lists the violating paths sorted and names the
// remediation. On a red result, remove nothing from an agent session: report
// the paths and let the owner confirm what is scratch.
func TestEmbeddedCorpus_NoIgnoredArtifacts(t *testing.T) {
	var all []corpusHygieneViolation
	hit := map[string]bool{}
	for _, r := range corpusHygieneRoots {
		scan, err := scanCorpusHygiene(r.fsys, r.name, r.root, corpusArtifactExceptions)
		if err != nil {
			t.Fatalf("%s: walk %s: %v", r.name, r.root, err)
		}
		if scan.files == 0 {
			t.Fatalf("%s: walked 0 files under %s (embed walk regression)", r.name, r.root)
		}
		for _, k := range scan.exhit {
			hit[k] = true
		}
		t.Logf("%s: %d files under %s, %d violation(s), %d exception(s) hit", r.name, scan.files, r.root, len(scan.found), len(scan.exhit))
		all = append(all, scan.found...)
	}
	for p := range corpusArtifactExceptions {
		if !hit[p] {
			t.Errorf("stale corpus artifact exception %q: no covered root holds that path; remove the entry", p)
		}
	}
	if len(all) == 0 {
		return
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].path != all[j].path {
			return all[i].path < all[j].path
		}
		return all[i].reason < all[j].reason
	})
	var b strings.Builder
	fmt.Fprintf(&b, "%d ignored-artifact path(s) in the covered embedded filesystems (sorted):\n", len(all))
	for _, v := range all {
		fmt.Fprintf(&b, "  %s: %s [%s]\n", v.path, v.reason, v.fsys)
	}
	b.WriteString(corpusHygieneRemediation)
	t.Error(b.String())
}

// TestCorpusHygieneClassifier is the synthetic red/green control for the
// hygiene walker. Every case plants files in an fstest.MapFS and runs the SAME
// checker the real roots use (scanCorpusHygiene -> corpusHygieneReasons), so
// each rejection and acceptance rule has a committed positive control without
// touching the embedded corpus. want maps a root-relative path to the exact
// reason(s) it must report; wantStale lists the exception keys that must be
// reported as stale.
func TestCorpusHygieneClassifier(t *testing.T) {
	const root = "templates/fixture"
	const under = `underscore-prefixed path component "_keep"; Python bytecode suffix ".pyc"`
	for _, tc := range []struct {
		name      string
		files     []string          // root-relative files to plant
		exempt    map[string]string // exact embedded-path exceptions
		want      map[string]string // root-relative path -> expected reason(s); nil = clean
		wantStale []string          // exception keys that must be reported stale
	}{
		{"clean_plain_files",
			[]string{"README.md", "pkg/agent.md", "pkg/scripts/run.sh"}, nil, nil, nil},
		{"dot_components_are_legitimate",
			[]string{".opencode/agents/build.md", ".local/state.json", ".gitkeep", "pkg/.hidden.md"}, nil, nil, nil},
		{"underscore_inside_a_component_is_legitimate",
			[]string{"pkg/my_file.py", "pkg/a_b/c.md", "pkg/run_py.py"}, nil, nil, nil},
		{"root_underscore_directory",
			[]string{"_scratch/x", "README.md"}, nil,
			map[string]string{"_scratch/x": `underscore-prefixed path component "_scratch"`}, nil},
		{"nested_underscore_directory",
			[]string{"pkg/.opencode/skills/_drafts/x.md"}, nil,
			map[string]string{"pkg/.opencode/skills/_drafts/x.md": `underscore-prefixed path component "_drafts"`}, nil},
		{"underscore_prefixed_file_name",
			[]string{"pkg/_notes.md"}, nil,
			map[string]string{"pkg/_notes.md": `underscore-prefixed path component "_notes.md"`}, nil},
		{"bytecode_pyo",
			[]string{"pkg/mod.pyo"}, nil,
			map[string]string{"pkg/mod.pyo": `Python bytecode suffix ".pyo"`}, nil},
		{"bytecode_without_underscore_directory",
			[]string{"pkg/cache/mod.cpython-312.pyc"}, nil,
			map[string]string{"pkg/cache/mod.cpython-312.pyc": `Python bytecode suffix ".pyc"`}, nil},
		{"pycache_reports_both_rules",
			[]string{"pkg/__pycache__/x.pyc"}, nil,
			map[string]string{"pkg/__pycache__/x.pyc": `underscore-prefixed path component "__pycache__"; Python bytecode suffix ".pyc"`}, nil},
		{"suffix_must_terminate_the_name",
			[]string{"pkg/x.pyc.md", "pkg/notes.pycache", "pkg/pyc"}, nil, nil, nil},
		{"exact_exception_matches_one_file",
			[]string{"pkg/_keep/x.pyc"},
			map[string]string{root + "/pkg/_keep/x.pyc": "reviewed fixture exception"}, nil, nil},
		{"exception_is_not_a_subtree",
			[]string{"pkg/_keep/x.pyc", "pkg/_keep/y.pyc"},
			map[string]string{root + "/pkg/_keep/x.pyc": "reviewed fixture exception"},
			map[string]string{"pkg/_keep/y.pyc": under}, nil},
		{"exception_is_not_a_basename",
			[]string{"pkg/_keep/x.pyc", "pkg/other/x.pyc"},
			map[string]string{root + "/pkg/_keep/x.pyc": "reviewed fixture exception"},
			map[string]string{"pkg/other/x.pyc": `Python bytecode suffix ".pyc"`}, nil},
		{"exception_is_not_a_glob",
			[]string{"pkg/_keep/x.pyc"},
			map[string]string{root + "/pkg/*/x.pyc": "glob keys never match"},
			map[string]string{"pkg/_keep/x.pyc": under}, []string{root + "/pkg/*/x.pyc"}},
		{"directory_exception_exempts_nothing",
			[]string{"pkg/_keep/x.pyc"},
			map[string]string{root + "/pkg/_keep": "a directory entry"},
			map[string]string{"pkg/_keep/x.pyc": under}, []string{root + "/pkg/_keep"}},
		{"stale_exception_on_a_clean_tree",
			[]string{"README.md"},
			map[string]string{root + "/gone/_x.pyc": "path no longer exists"},
			nil, []string{root + "/gone/_x.pyc"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := fstest.MapFS{}
			for _, f := range tc.files {
				m[root+"/"+f] = &fstest.MapFile{Data: []byte("x")}
			}
			scan, err := scanCorpusHygiene(m, "MapFS", root, tc.exempt)
			if err != nil {
				t.Fatalf("scan: %v", err)
			}
			if scan.files != len(tc.files) {
				t.Fatalf("files = %d, want %d", scan.files, len(tc.files))
			}
			got := map[string]string{}
			for _, v := range scan.found {
				got[strings.TrimPrefix(v.path, root+"/")] = v.reason
			}
			for _, p := range unionKeys(got, tc.want) {
				if got[p] != tc.want[p] {
					t.Errorf("%s: reason = %q, want %q", p, got[p], tc.want[p])
				}
			}
			var stale []string
			hit := map[string]bool{}
			for _, k := range scan.exhit {
				hit[k] = true
			}
			for k := range tc.exempt {
				if !hit[k] {
					stale = append(stale, k)
				}
			}
			sort.Strings(stale)
			if !slices.Equal(stale, tc.wantStale) {
				t.Errorf("stale exceptions = %q, want %q", stale, tc.wantStale)
			}
		})
	}
}

// unionKeys returns the sorted union of the key sets of a and b.
func unionKeys(a, b map[string]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range []map[string]string{a, b} {
		for k := range m {
			if !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
	}
	sort.Strings(out)
	return out
}

// scanCorpusHygiene walks fsys from root and classifies every FILE with
// corpusHygieneReasons. exempt is consulted by exact embedded path only, and
// only for files: a directory entry is never looked up, so an exception can
// never exempt a subtree. The walk surfaces every read error instead of
// skipping it — a subtree that cannot be read must fail, not pass unseen.
func scanCorpusHygiene(fsys fs.FS, name, root string, exempt map[string]string) (corpusHygieneScan, error) {
	var scan corpusHygieneScan
	err := fs.WalkDir(fsys, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		scan.files++
		if _, ok := exempt[p]; ok {
			scan.exhit = append(scan.exhit, p)
			return nil
		}
		reasons := corpusHygieneReasons(strings.TrimPrefix(p, root+"/"))
		if len(reasons) == 0 {
			return nil
		}
		scan.found = append(scan.found, corpusHygieneViolation{fsys: name, path: p, reason: strings.Join(reasons, "; ")})
		return nil
	})
	return scan, err
}

// corpusHygieneReasons returns every hygiene rule the root-relative FILE path
// rel violates, or nil when it is clean. The rules are closed and
// deterministic:
//
//   - any "/"-separated component that begins with "_" — scratch or cache
//     directories such as _scratch and __pycache__, and underscore-prefixed
//     file names alike;
//   - a base name ending in one of corpusBytecodeSuffixes (.pyc / .pyo).
//
// Ordinary dot components (.opencode, .local, .gitkeep) and an underscore that
// does not lead its component (my_file.py) are legitimate: they are the reason
// the embed directives carry `all:` in the first place.
func corpusHygieneReasons(rel string) []string {
	var reasons []string
	for _, comp := range strings.Split(rel, "/") {
		if strings.HasPrefix(comp, "_") {
			reasons = append(reasons, fmt.Sprintf("underscore-prefixed path component %q", comp))
		}
	}
	base := path.Base(rel)
	for _, suffix := range corpusBytecodeSuffixes {
		if strings.HasSuffix(base, suffix) {
			reasons = append(reasons, fmt.Sprintf("Python bytecode suffix %q", suffix))
		}
	}
	return reasons
}
