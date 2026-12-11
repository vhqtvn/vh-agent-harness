package corpus

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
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
//
// Seven corpus.go embed declarations use all: to retain dot-prefixed content;
// MigrationsFS instead uses templates/migrations/*. These tests inspect files
// actually present in the enrolled embedded filesystems, not every source file.
// Embed selection does not consult gitignore. The repository ignores
// __pycache__/ and *.pyc; rejecting *.pyo and other underscore-prefixed paths
// is additional hygiene policy, not a claim that git ignores those paths.
//
// Core and selected overlays feed rendering. Other embedded roots serve
// bootstrap, examples, scaffolding, documentation, prompts or migrations;
// embedding an artifact does not mean it becomes managed rendered output.
// ExamplesFS is covered with one exact-location directory-component allowance,
// not a subtree exemption. Nested underscore components and bytecode remain
// checked. Required all: directives remain unchanged.
//
// The classifier is a closed rule set. These tests neither filter rendering
// nor change doctor enumeration, prevent unchecked builds, or guarantee that
// artifacts cannot enter a binary. Embed-time controls must plant fixtures
// before compiling the scratch test binary, never in the live templates tree.
// ---------------------------------------------------------------------------

// corpusHygieneRoots pairs every embedded filesystem the hygiene walker covers
// with its declared templates/... root (the constants in corpus.go).
//
// It is also the independent enrollment ledger: TestEmbeddedCorpus_EveryEmbedCovered
// reconciles the embed directives parsed from source against these NAMES,
// never against the parser's own output, so a new declaration fails until its
// filesystem is enrolled here or corpusEmbedExclusions carries a reasoned entry
// for it. Whether a name is paired with the right filesystem and root remains
// a review responsibility; the zero-walk check only proves a pair is not empty.
var corpusHygieneRoots = []struct {
	name string
	fsys fs.FS
	root string
}{
	{"CoreFS", CoreFS, CoreDir},
	{"OverlaysFS", OverlaysFS, OverlaysDir},
	{"InstallFS", InstallFS, InstallDir},
	{"ExamplesFS", ExamplesFS, ExamplesDir},
	{"OverlaySkeletonFS", OverlaySkeletonFS, OverlaySkeletonDir},
	{"DocsFS", DocsFS, DocsDir},
	{"SysPromptsFS", SysPromptsFS, SysPromptsDir},
	{"MigrationsFS", MigrationsFS, MigrationsDir},
}

// corpusEmbedExclusions lists, with its reviewed reason, every embed
// declaration that is deliberately NOT enrolled in corpusHygieneRoots — for
// example a future embedded scalar such as a version string, which is no
// filesystem to walk. It is INTENTIONALLY EMPTY. An ID may not be both covered
// and excluded, an exclusion needs a nonblank reason, and one whose
// declaration is gone is reported stale.
var corpusEmbedExclusions = map[string]string{}

// corpusArtifactExceptions is the EXACT-PATH exception table of the hygiene
// walker: key = one file's path exactly as walked in the embedded filesystem
// (the root-prefixed templates/... path, e.g.
// "templates/core/.opencode/scripts/_keep/x.pyc"), value = the reviewed reason
// that path is legitimate.
//
// It is INTENTIONALLY EMPTY. An entry is NECESSARY ONLY for a file the rules
// still reject: the walker classifies first and consults the table only for a
// violating file, so an entry for a file the rules already accept is never hit
// and is reported stale. An entry exempts exactly one file in one root: there
// is no glob, prefix, basename or subtree matching, so an entry naming a
// directory exempts nothing beneath it. Add an entry only for an evidenced
// legitimate path that a review accepted, never to silence a scratch artifact,
// and remove it once the path is gone.
var corpusArtifactExceptions = map[string]string{}

// corpusUnderscoreDirectoryAllowances relieves the underscore rule for ONE
// directory component at ONE exact location: key = the component's full
// embedded path (root-prefixed, no trailing slash), value = the reviewed
// reason its underscore name is intentional.
//
// The relief is component-level, never a subtree exemption. A file beneath the
// keyed directory is relieved of that component's finding only: a sibling with
// a longer name, the same name at any other location, a nested underscore
// directory and a bytecode suffix are all still rejected, and so is a file
// sitting at the key itself. An allowance no covered root used — the directory
// was renamed, moved or removed — is reported stale and fails the test.
var corpusUnderscoreDirectoryAllowances = map[string]string{
	"templates/examples/.vh-agent-harness/overlays/_pack-skeleton": "shipped example overlay-pack skeleton; its underscore directory name is intentional",
}

// corpusBytecodeSuffixes are the Python bytecode file suffixes the walker
// rejects wherever they appear in a covered root. Matching is case-sensitive
// and anchored to the end of the base name: pkg/Upper.PYC is accepted beside a
// rejected pkg/mod.pyc. That pins existing behavior; it is not evidence that
// uppercase bytecode cannot exist.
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
	exhit []string // exception keys whose file still violated a rule
	ahit  []string // allowances that relieved an ancestor directory's finding
}

// TestEmbeddedCorpus_NoIgnoredArtifacts walks every enrolled root and fails on
// each file the classifier rejects, on each exception or allowance no root
// used, and on a root that walks zero files. Violations are reported through
// corpusHygieneReport: sorted by path, reason and filesystem, then the
// remediation. Stale entries are reported separately, each by its own line.
//
// On a red result, remove nothing from an agent session: report the paths and
// let the owner confirm what is scratch.
func TestEmbeddedCorpus_NoIgnoredArtifacts(t *testing.T) {
	var all []corpusHygieneViolation
	hit := map[string]bool{}
	used := map[string]bool{}
	for _, r := range corpusHygieneRoots {
		scan, err := scanCorpusHygiene(r.fsys, r.name, r.root, corpusArtifactExceptions, corpusUnderscoreDirectoryAllowances)
		if err != nil {
			t.Fatalf("%s: walk %s: %v", r.name, r.root, err)
		}
		if scan.files == 0 {
			t.Fatalf("%s: walked 0 files under %s (embed walk regression)", r.name, r.root)
		}
		for _, k := range scan.exhit {
			hit[k] = true
		}
		for _, k := range scan.ahit {
			used[k] = true
		}
		t.Logf("%s: %d files under %s, %d violation(s), %d exception(s) hit, %d allowance(s) used",
			r.name, scan.files, r.root, len(scan.found), len(scan.exhit), len(scan.ahit))
		all = append(all, scan.found...)
	}
	for _, p := range staleCorpusExceptions(corpusArtifactExceptions, hit) {
		t.Errorf("stale corpus artifact exception %q: no covered root holds a violating file at that path; remove the entry", p)
	}
	for _, p := range staleCorpusExceptions(corpusUnderscoreDirectoryAllowances, used) {
		t.Errorf("stale corpus underscore-directory allowance %q: no covered root holds an underscore directory component at that path; remove the entry", p)
	}
	if report := corpusHygieneReport(all); report != "" {
		t.Error(report)
	}
}

// TestEmbeddedCorpus_EveryEmbedCovered is the root-list check. It parses the
// package's own source for //go:embed directives and fails, by name and source
// location, unless every declared variable is enrolled in corpusHygieneRoots
// or excluded with a reason. An embed added to corpus.go therefore cannot slip
// past a hand-kept list.
//
// Discovery reads the source tree, so it sees every non-test file including
// build-constrained ones: a source-wide inventory, not a claim about which
// files a given target compiles.
func TestEmbeddedCorpus_EveryEmbedCovered(t *testing.T) {
	declared, err := discoverCorpusEmbeds(os.DirFS("."))
	if err != nil {
		t.Fatalf("discover embeds: %v", err)
	}
	covered := make([]string, 0, len(corpusHygieneRoots))
	for _, r := range corpusHygieneRoots {
		covered = append(covered, r.name)
	}
	for _, d := range validateCorpusEmbedCoverage(declared, covered, corpusEmbedExclusions) {
		t.Error(d)
	}
}

// TestCorpusHygieneClassifier is the synthetic red/green control for the
// hygiene walker. Every case plants files in an fstest.MapFS and runs the SAME
// checker the real roots use (scanCorpusHygiene -> corpusHygieneReasons), so
// each rejection and acceptance rule has a committed positive control without
// touching the embedded corpus. want maps a root-relative path to the exact
// reason(s) it must report; wantStale lists the exception keys that must be
// reported stale, wantUnused the allowance keys no planted file used, and
// wantErr the exact error a malformed allowance must abort the walk with.
func TestCorpusHygieneClassifier(t *testing.T) {
	const root = "templates/fixture"
	const under = `underscore-prefixed path component "_keep"; Python bytecode suffix ".pyc"`
	const skeleton = ".vh-agent-harness/overlays/_pack-skeleton"
	const skeletonDir = ExamplesDir + "/" + skeleton // the shipped allowance's location
	const fixtureSkeleton = root + "/" + skeleton
	const allowanceReason = "fixture skeleton; its underscore directory name is intentional"
	for _, tc := range []struct {
		name       string
		files      []string          // root-relative files to plant
		exempt     map[string]string // exact embedded-path exceptions
		want       map[string]string // root-relative path -> expected reason(s); nil = clean
		wantStale  []string          // exception keys that must be reported stale
		allow      map[string]string // exact embedded-directory allowances
		wantUnused []string          // allowance keys that must be reported unused
		wantErr    string            // exact walk error; "" = the walk must succeed
		at         string            // root to walk; "" = the shared fixture root
	}{
		{"clean_plain_files",
			[]string{"README.md", "pkg/agent.md", "pkg/scripts/run.sh"}, nil, nil, nil, nil, nil, "", ""},
		{"dot_components_are_legitimate",
			[]string{".opencode/agents/build.md", ".local/state.json", ".gitkeep", "pkg/.hidden.md"}, nil, nil, nil, nil, nil, "", ""},
		{"underscore_inside_a_component_is_legitimate",
			[]string{"pkg/my_file.py", "pkg/a_b/c.md", "pkg/run_py.py"}, nil, nil, nil, nil, nil, "", ""},
		{"root_underscore_directory",
			[]string{"_scratch/x", "README.md"}, nil,
			map[string]string{"_scratch/x": `underscore-prefixed path component "_scratch"`}, nil, nil, nil, "", ""},
		{"nested_underscore_directory",
			[]string{"pkg/.opencode/skills/_drafts/x.md"}, nil,
			map[string]string{"pkg/.opencode/skills/_drafts/x.md": `underscore-prefixed path component "_drafts"`}, nil, nil, nil, "", ""},
		{"underscore_prefixed_file_name",
			[]string{"pkg/_notes.md"}, nil,
			map[string]string{"pkg/_notes.md": `underscore-prefixed path component "_notes.md"`}, nil, nil, nil, "", ""},
		{"bytecode_pyo",
			[]string{"pkg/mod.pyo"}, nil,
			map[string]string{"pkg/mod.pyo": `Python bytecode suffix ".pyo"`}, nil, nil, nil, "", ""},
		{"bytecode_without_underscore_directory",
			[]string{"pkg/cache/mod.cpython-312.pyc"}, nil,
			map[string]string{"pkg/cache/mod.cpython-312.pyc": `Python bytecode suffix ".pyc"`}, nil, nil, nil, "", ""},
		{"pycache_reports_both_rules",
			[]string{"pkg/__pycache__/x.pyc"}, nil,
			map[string]string{"pkg/__pycache__/x.pyc": `underscore-prefixed path component "__pycache__"; Python bytecode suffix ".pyc"`}, nil, nil, nil, "", ""},
		{"suffix_must_terminate_the_name",
			[]string{"pkg/x.pyc.md", "pkg/notes.pycache", "pkg/pyc"}, nil, nil, nil, nil, nil, "", ""},
		{"exact_exception_matches_one_file",
			[]string{"pkg/_keep/x.pyc"},
			map[string]string{root + "/pkg/_keep/x.pyc": "reviewed fixture exception"}, nil, nil, nil, nil, "", ""},
		{"exception_is_not_a_subtree",
			[]string{"pkg/_keep/x.pyc", "pkg/_keep/y.pyc"},
			map[string]string{root + "/pkg/_keep/x.pyc": "reviewed fixture exception"},
			map[string]string{"pkg/_keep/y.pyc": under}, nil, nil, nil, "", ""},
		{"exception_is_not_a_basename",
			[]string{"pkg/_keep/x.pyc", "pkg/other/x.pyc"},
			map[string]string{root + "/pkg/_keep/x.pyc": "reviewed fixture exception"},
			map[string]string{"pkg/other/x.pyc": `Python bytecode suffix ".pyc"`}, nil, nil, nil, "", ""},
		{"exception_is_not_a_glob",
			[]string{"pkg/_keep/x.pyc"},
			map[string]string{root + "/pkg/*/x.pyc": "glob keys never match"},
			map[string]string{"pkg/_keep/x.pyc": under}, []string{root + "/pkg/*/x.pyc"}, nil, nil, "", ""},
		{"directory_exception_exempts_nothing",
			[]string{"pkg/_keep/x.pyc"},
			map[string]string{root + "/pkg/_keep": "a directory entry"},
			map[string]string{"pkg/_keep/x.pyc": under}, []string{root + "/pkg/_keep"}, nil, nil, "", ""},
		{"stale_exception_on_a_clean_tree",
			[]string{"README.md"},
			map[string]string{root + "/gone/_x.pyc": "path no longer exists"},
			nil, []string{root + "/gone/_x.pyc"}, nil, nil, "", ""},
		// Note 3: an exception is necessary only for a file the rules still
		// reject, and the stale report is sorted.
		{name: "exception_on_a_clean_file_is_stale",
			files:     []string{"README.md"},
			exempt:    map[string]string{root + "/README.md": "file the rules already accept"},
			wantStale: []string{root + "/README.md"}},
		{name: "stale_exceptions_are_sorted",
			files: []string{"README.md"},
			exempt: map[string]string{
				root + "/aaa/_y.pyc": "missing file",
				root + "/ggg/_x.pyc": "missing file",
				root + "/mmm/_z.pyc": "missing file",
			},
			wantStale: []string{root + "/aaa/_y.pyc", root + "/ggg/_x.pyc", root + "/mmm/_z.pyc"}},
		// Note 4: suffix matching stays case-sensitive; uppercase is
		// characterized, not endorsed.
		{name: "uppercase_bytecode_suffix_is_accepted",
			files: []string{"pkg/Upper.PYC", "pkg/mod.pyc"},
			want:  map[string]string{"pkg/mod.pyc": `Python bytecode suffix ".pyc"`}},
		// D1: the allowance is one exact directory component. These arms plant
		// the skeleton's relative paths under ExamplesDir, as shipped.
		{name: "allowance_relieves_the_exact_component",
			at:    ExamplesDir,
			files: []string{"README.md", skeleton + "/agents/x.md"},
			allow: map[string]string{skeletonDir: allowanceReason}},
		{name: "allowance_one_level_up_is_rejected",
			at:         ExamplesDir,
			files:      []string{".vh-agent-harness/_pack-skeleton/x.md"},
			allow:      map[string]string{skeletonDir: allowanceReason},
			want:       map[string]string{".vh-agent-harness/_pack-skeleton/x.md": `underscore-prefixed path component "_pack-skeleton"`},
			wantUnused: []string{skeletonDir}},
		{name: "allowance_one_level_down_is_rejected",
			at:         ExamplesDir,
			files:      []string{".vh-agent-harness/overlays/other/_pack-skeleton/x.md"},
			allow:      map[string]string{skeletonDir: allowanceReason},
			want:       map[string]string{".vh-agent-harness/overlays/other/_pack-skeleton/x.md": `underscore-prefixed path component "_pack-skeleton"`},
			wantUnused: []string{skeletonDir}},
		{name: "allowance_is_not_a_subtree",
			at:    ExamplesDir,
			files: []string{skeleton + "/agents/x.md", skeleton + "/_draft/x.md", skeleton + "/_pack-skeleton/x.md"},
			allow: map[string]string{skeletonDir: allowanceReason},
			want: map[string]string{
				skeleton + "/_draft/x.md":         `underscore-prefixed path component "_draft"`,
				skeleton + "/_pack-skeleton/x.md": `underscore-prefixed path component "_pack-skeleton"`,
			}},
		// A nested directory repeating the allowed ancestor's name is still
		// rejected, but it is the ANCESTOR whose finding was relieved, so it
		// cannot hide the allowance's use — with or without a file exception.
		{name: "nested_same_name_does_not_hide_the_allowance",
			at:    ExamplesDir,
			files: []string{skeleton + "/_pack-skeleton/x.md"},
			allow: map[string]string{skeletonDir: allowanceReason},
			want:  map[string]string{skeleton + "/_pack-skeleton/x.md": `underscore-prefixed path component "_pack-skeleton"`}},
		{name: "exempted_nested_same_name_file_still_credits_the_allowance",
			at:     ExamplesDir,
			files:  []string{skeleton + "/_pack-skeleton/x.md"},
			exempt: map[string]string{skeletonDir + "/_pack-skeleton/x.md": "reviewed fixture exception"},
			allow:  map[string]string{skeletonDir: allowanceReason}},
		{name: "allowance_is_not_a_prefix",
			at:         ExamplesDir,
			files:      []string{".vh-agent-harness/overlays/_pack-skeleton-old/x.md"},
			allow:      map[string]string{skeletonDir: allowanceReason},
			want:       map[string]string{".vh-agent-harness/overlays/_pack-skeleton-old/x.md": `underscore-prefixed path component "_pack-skeleton-old"`},
			wantUnused: []string{skeletonDir}},
		{name: "allowance_is_root_prefixed",
			at:         DocsDir,
			files:      []string{skeleton + "/agents/x.md"},
			allow:      map[string]string{skeletonDir: allowanceReason},
			want:       map[string]string{skeleton + "/agents/x.md": `underscore-prefixed path component "_pack-skeleton"`},
			wantUnused: []string{skeletonDir}},
		{name: "allowance_never_covers_the_terminal_file",
			at:         ExamplesDir,
			files:      []string{skeleton},
			allow:      map[string]string{skeletonDir: allowanceReason},
			want:       map[string]string{skeleton: `underscore-prefixed path component "_pack-skeleton"`},
			wantUnused: []string{skeletonDir}},
		{name: "allowance_leaves_bytecode_checked",
			at:    ExamplesDir,
			files: []string{skeleton + "/agents/x.md", skeleton + "/agents/x.pyc", skeleton + "/agents/x.pyo"},
			allow: map[string]string{skeletonDir: allowanceReason},
			want: map[string]string{
				skeleton + "/agents/x.pyc": `Python bytecode suffix ".pyc"`,
				skeleton + "/agents/x.pyo": `Python bytecode suffix ".pyo"`,
			}},
		{name: "allowance_cache_reports_both_rules",
			at:    ExamplesDir,
			files: []string{skeleton + "/__pycache__/x.pyc"},
			allow: map[string]string{skeletonDir: allowanceReason},
			want:  map[string]string{skeleton + "/__pycache__/x.pyc": `underscore-prefixed path component "__pycache__"; Python bytecode suffix ".pyc"`}},
		{name: "allowance_key_in_the_exception_table_exempts_nothing",
			at:        ExamplesDir,
			files:     []string{skeleton + "/agents/x.pyc"},
			exempt:    map[string]string{skeletonDir: "a directory key"},
			allow:     map[string]string{skeletonDir: allowanceReason},
			want:      map[string]string{skeleton + "/agents/x.pyc": `Python bytecode suffix ".pyc"`},
			wantStale: []string{skeletonDir}},
		{name: "unused_allowance_is_stale",
			files:      []string{"README.md"},
			allow:      map[string]string{skeletonDir: allowanceReason},
			wantUnused: []string{skeletonDir}},
		{name: "allowance_for_an_unflagged_component_is_stale",
			files:      []string{"pkg/plain/x.md"},
			allow:      map[string]string{root + "/pkg/plain": "nothing to relieve"},
			wantUnused: []string{root + "/pkg/plain"}},
		{name: "allowance_with_a_blank_reason_fails",
			files:   []string{"README.md"},
			allow:   map[string]string{fixtureSkeleton: "  "},
			wantErr: `malformed corpus underscore-directory allowance "` + fixtureSkeleton + `": blank reason`},
		{name: "allowance_key_with_a_trailing_slash_fails",
			files:   []string{"README.md"},
			allow:   map[string]string{fixtureSkeleton + "/": allowanceReason},
			wantErr: `malformed corpus underscore-directory allowance "` + fixtureSkeleton + `/": not an exact directory path under ` + root},
		{name: "allowance_key_that_is_not_canonical_fails",
			files:   []string{"README.md"},
			allow:   map[string]string{root + "/pkg/../_pack-skeleton": allowanceReason},
			wantErr: `malformed corpus underscore-directory allowance "` + root + `/pkg/../_pack-skeleton": not an exact directory path under ` + root},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at := tc.at
			if at == "" {
				at = root
			}
			m := fstest.MapFS{}
			for _, f := range tc.files {
				m[at+"/"+f] = &fstest.MapFile{Data: []byte("x")}
			}
			scan, err := scanCorpusHygiene(m, "MapFS", at, tc.exempt, tc.allow)
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("scan error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("scan: %v", err)
			}
			if scan.files != len(tc.files) {
				t.Fatalf("files = %d, want %d", scan.files, len(tc.files))
			}
			got := map[string]string{}
			for _, v := range scan.found {
				got[strings.TrimPrefix(v.path, at+"/")] = v.reason
			}
			for _, p := range unionKeys(got, tc.want) {
				if got[p] != tc.want[p] {
					t.Errorf("%s: reason = %q, want %q", p, got[p], tc.want[p])
				}
			}
			hit := map[string]bool{}
			for _, k := range scan.exhit {
				hit[k] = true
			}
			used := map[string]bool{}
			for _, k := range scan.ahit {
				used[k] = true
			}
			if stale := staleCorpusExceptions(tc.exempt, hit); !slices.Equal(stale, tc.wantStale) {
				t.Errorf("stale exceptions = %q, want %q", stale, tc.wantStale)
			}
			if unused := staleCorpusExceptions(tc.allow, used); !slices.Equal(unused, tc.wantUnused) {
				t.Errorf("unused allowances = %q, want %q", unused, tc.wantUnused)
			}
		})
	}
}

// TestStaleCorpusExceptions pins the shared stale-entry check that both the
// matrix above and the real roots use: an entry is stale unless a covered root
// used it, a hit without an entry is ignored, and the stale keys come back
// sorted.
func TestStaleCorpusExceptions(t *testing.T) {
	for _, tc := range []struct {
		name   string
		exempt map[string]string
		hit    map[string]bool
		want   []string
	}{
		{"nil_table_is_not_stale", nil, nil, nil},
		{"every_entry_used", map[string]string{"a": "r", "b": "r"}, map[string]bool{"a": true, "b": true}, nil},
		{"unused_entry_is_stale", map[string]string{"gone": "r", "kept": "r"}, map[string]bool{"kept": true}, []string{"gone"}},
		{"stale_keys_sorted", map[string]string{"z": "r", "a": "r", "m": "r", "k": "r"}, map[string]bool{"k": true}, []string{"a", "m", "z"}},
		{"hit_without_an_entry_is_ignored", map[string]string{"kept": "r"}, map[string]bool{"kept": true, "other": true}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := staleCorpusExceptions(tc.exempt, tc.hit); !slices.Equal(got, tc.want) {
				t.Errorf("stale = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestCorpusHygieneReport pins the real-root failure message end to end: the
// count header, one line per violation sorted by path, then reason, then
// filesystem label, and the remediation exactly once.
func TestCorpusHygieneReport(t *testing.T) {
	if got := corpusHygieneReport(nil); got != "" {
		t.Errorf("report for no violations = %q, want \"\"", got)
	}
	const pyc = `Python bytecode suffix ".pyc"`
	// Out of order in every sort key, with ties on path and reason.
	found := []corpusHygieneViolation{
		{"N", "a/_d/x", `underscore-prefixed path component "_d"`},
		{"Z", "b/x.pyc", pyc},
		{"A", "c/x", `underscore-prefixed path component "_c"`},
		{"A", "b/x.pyc", pyc},
		{"M", "a/_d/x", `underscore-prefixed path component "__pycache__"`},
	}
	want := "5 ignored-artifact path(s) in the covered embedded filesystems (sorted):\n" +
		"  a/_d/x: underscore-prefixed path component \"__pycache__\" [M]\n" +
		"  a/_d/x: underscore-prefixed path component \"_d\" [N]\n" +
		"  b/x.pyc: Python bytecode suffix \".pyc\" [A]\n" +
		"  b/x.pyc: Python bytecode suffix \".pyc\" [Z]\n" +
		"  c/x: underscore-prefixed path component \"_c\" [A]\n" +
		corpusHygieneRemediation
	got := corpusHygieneReport(found)
	if got != want {
		t.Errorf("report =\n%s\nwant\n%s", got, want)
	}
	if n := strings.Count(got, corpusHygieneRemediation); n != 1 {
		t.Errorf("report carries the remediation %d times, want exactly 1", n)
	}
}

// corpusEmbedDecl is one embed declaration's target: the package-level variable
// it initializes, at the source location of its first directive.
type corpusEmbedDecl struct {
	name string
	file string
	line int
}

// TestDiscoverCorpusEmbeds pins the source parser behind the root-list check
// on synthetic module roots: which comments are directives, which files are
// read, how a directive finds its variable, and which shapes fail visibly
// instead of being skipped.
func TestDiscoverCorpusEmbeds(t *testing.T) {
	for _, tc := range []struct {
		name       string
		files      map[string]string // module-root files to plant (path -> content)
		want       []corpusEmbedDecl
		wantErr    string // substring of the expected error; "" = discovery must succeed
		unreadable string // file whose open must fail; "" = every file is readable
	}{
		{name: "directive_binds_the_var_that_follows",
			files: map[string]string{"corpus.go": `package corpus

import "embed"

// CoreFS doc.
//
//go:embed all:templates/core
var CoreFS embed.FS

//go:embed all:templates/install

var InstallFS embed.FS
`},
			want: []corpusEmbedDecl{{"CoreFS", "corpus.go", 7}, {"InstallFS", "corpus.go", 10}}},
		{name: "grouped_specs_take_their_own_directive",
			files: map[string]string{"corpus.go": `package corpus

import "embed"

var (
	// Doc line.
	//go:embed templates/a/*
	AlphaFS embed.FS

	BetaFS embed.FS

	//go:embed all:templates/b
	// A // comment may still separate the directive from the declaration.
	GammaFS embed.FS
)
`},
			want: []corpusEmbedDecl{{"AlphaFS", "corpus.go", 7}, {"GammaFS", "corpus.go", 12}}},
		{name: "multiple_directives_enroll_once",
			files: map[string]string{"multi.go": `package corpus

import "embed"

//go:embed templates/x
//go:embed templates/y
//go:embed static/*
var MultiFS embed.FS
`},
			want: []corpusEmbedDecl{{"MultiFS", "multi.go", 5}}},
		{name: "every_embed_variable_type_is_inventoried",
			files: map[string]string{"scalars.go": `package corpus

import _ "embed"

//go:embed VERSION
var version string

//go:embed logo.png
var logo []byte
`},
			want: []corpusEmbedDecl{{"version", "scalars.go", 5}, {"logo", "scalars.go", 8}}},
		{name: "test_non_go_and_nested_files_are_not_read",
			files: map[string]string{
				"a_test.go":      "package corpus\n\n//go:embed all:test-only\nvar TestOnlyFS embed.FS\n",
				"nested/deep.go": "package deep\n\n//go:embed all:nested\nvar NestedFS embed.FS\n",
				"notes.txt":      "//go:embed all:not-go\nvar NotGoFS embed.FS\n",
				"z.go":           "package corpus\n\n//go:embed all:templates/real\nvar RealFS embed.FS\n",
			},
			want: []corpusEmbedDecl{{"RealFS", "z.go", 3}}},
		{name: "strings_block_comments_and_lookalikes_are_not_directives",
			files: map[string]string{"lookalikes.go": "package corpus\n\nimport \"embed\"\n\nconst doc = `\n//go:embed all:inside-a-string\nvar InStringFS embed.FS\n`\n\n/* //go:embed all:inside-a-block-comment\nvar InBlockFS embed.FS */\n\n// The //go:embed directive is discussed here.\n// go:embed all:space-after-the-slashes\n//#go:embed all:hash-before-go\n\n//go:embed all:templates/real\nvar RealFS embed.FS\n\n//go:embedded all:keyword-prefix\nvar PrefixFS embed.FS\n\n//go:embed*.txt\nvar GluedFS embed.FS\n"},
			want:  []corpusEmbedDecl{{"RealFS", "lookalikes.go", 17}}},
		{name: "tab_separated_directive_is_recognized",
			files: map[string]string{"tabs.go": "package corpus\n\nimport \"embed\"\n\n//go:embed\tall:templates/tab-separated\nvar TabFS embed.FS\n"},
			want:  []corpusEmbedDecl{{"TabFS", "tabs.go", 5}}},
		{name: "same_name_in_two_files_are_two_declarations",
			files: map[string]string{
				"a.go": "package corpus\n\nimport \"embed\"\n\n//go:embed all:templates/a\nvar TwinFS embed.FS\n",
				"b.go": "package corpus\n\nimport \"embed\"\n\n//go:embed all:templates/b\nvar TwinFS embed.FS\n",
			},
			want: []corpusEmbedDecl{{"TwinFS", "a.go", 5}, {"TwinFS", "b.go", 5}}},
		{name: "build_tagged_source_is_included",
			files: map[string]string{"tagged.go": "//go:build linux\n\npackage corpus\n\n//go:embed all:templates/linux-only\nvar LinuxOnlyFS embed.FS\n"},
			want:  []corpusEmbedDecl{{"LinuxOnlyFS", "tagged.go", 5}}},
		{name: "parse_error_fails_visibly",
			files:   map[string]string{"broken.go": "package corpus\n\n//go:embed all:x\nvar BrokenFS embed.FS\n\nfunc (\n"},
			wantErr: "embed discovery: parse broken.go:"},
		{name: "read_error_fails_visibly",
			files:      map[string]string{"secret.go": "package corpus\n\n//go:embed all:x\nvar SecretFS embed.FS\n"},
			wantErr:    "embed discovery: read secret.go: permission denied",
			unreadable: "secret.go"},
		{name: "directive_before_a_non_var_is_unsupported",
			files:   map[string]string{"misplaced.go": "package corpus\n\n//go:embed all:x\nconst Kind = 1\n\nvar LaterFS embed.FS\n"},
			wantErr: "embed discovery: unsupported or ambiguous directive-to-identifier association at misplaced.go:3"},
		{name: "directive_inside_a_function_is_unsupported",
			files: map[string]string{"infunc.go": `package corpus

func f() {
	//go:embed all:x
	var local embed.FS
	_ = local
}

var AfterFS embed.FS
`},
			wantErr: "embed discovery: unsupported or ambiguous directive-to-identifier association at infunc.go:4"},
		{name: "directive_inside_a_const_group_is_unsupported",
			files:   map[string]string{"constgroup.go": "package corpus\n\nconst (\n\t//go:embed all:x\n\tKind = 1\n)\n\nvar LaterFS embed.FS\n"},
			wantErr: "embed discovery: unsupported or ambiguous directive-to-identifier association at constgroup.go:4"},
		{name: "directive_without_a_following_var_is_unsupported",
			files:   map[string]string{"dangling.go": "package corpus\n\nvar FirstFS embed.FS\n\n//go:embed all:x\n"},
			wantErr: "embed discovery: unsupported or ambiguous directive-to-identifier association at dangling.go:5"},
		{name: "directive_after_the_last_group_spec_is_unsupported",
			files:   map[string]string{"tail.go": "package corpus\n\nvar (\n\tFirstFS embed.FS\n\n\t//go:embed all:x\n)\n"},
			wantErr: "embed discovery: unsupported or ambiguous directive-to-identifier association at tail.go:6"},
		{name: "directive_above_a_var_group_is_unsupported",
			files:   map[string]string{"groupdoc.go": "package corpus\n\n//go:embed all:x\nvar (\n\tFirstFS embed.FS\n)\n"},
			wantErr: "embed discovery: unsupported or ambiguous directive-to-identifier association at groupdoc.go:3"},
		{name: "directive_inside_an_earlier_group_spec_is_unsupported",
			files: map[string]string{"ingroup.go": `package corpus

import "embed"

var (
	helper = func() int {
		//go:embed all:x
		return 1
	}()
	LaterFS embed.FS
)
`},
			wantErr: "embed discovery: unsupported or ambiguous directive-to-identifier association at ingroup.go:7"},
		{name: "directive_inside_an_earlier_group_spec_value_is_unsupported",
			files: map[string]string{"invalue.go": `package corpus

import "embed"

var (
	helper = []int{
		1,
		//go:embed all:x
	}
	LaterFS embed.FS
)
`},
			wantErr: "embed discovery: unsupported or ambiguous directive-to-identifier association at invalue.go:8"},
		{name: "directive_inside_an_earlier_declaration_is_unsupported",
			files: map[string]string{"ininit.go": `package corpus

import "embed"

var helper = []int{
	//go:embed all:x
}

var LaterFS embed.FS
`},
			wantErr: "embed discovery: unsupported or ambiguous directive-to-identifier association at ininit.go:6"},
		{name: "directive_trailing_a_declaration_is_unsupported",
			files:   map[string]string{"trailing.go": "package corpus\n\nvar FirstFS embed.FS //go:embed all:x\nvar SecondFS embed.FS\n"},
			wantErr: "embed discovery: unsupported or ambiguous directive-to-identifier association at trailing.go:3"},
		{name: "directive_on_a_multi_name_var_is_ambiguous",
			files:   map[string]string{"twins.go": "package corpus\n\n//go:embed all:x\nvar A, B embed.FS\n"},
			wantErr: "embed discovery: unsupported or ambiguous directive-to-identifier association at twins.go:3"},
		{name: "directive_before_package_is_unsupported",
			files:   map[string]string{"before_package.go": "//go:embed all:x\npackage corpus\n\nvar FirstFS embed.FS\n"},
			wantErr: "embed discovery: unsupported or ambiguous directive-to-identifier association at before_package.go:1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := fstest.MapFS{}
			for p, content := range tc.files {
				m[p] = &fstest.MapFile{Data: []byte(content)}
			}
			var source fs.FS = m
			if tc.unreadable != "" {
				source = unreadableFS{m, tc.unreadable}
			}
			got, err := discoverCorpusEmbeds(source)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("discover error = %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("discover: %v", err)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("declared = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// unreadableFS makes one named file fail to open, so a source file that cannot
// be read is proven to surface instead of vanishing from the inventory.
type unreadableFS struct {
	fs.FS
	name string
}

func (u unreadableFS) Open(name string) (fs.File, error) {
	if name == u.name {
		return nil, fs.ErrPermission
	}
	return u.FS.Open(name)
}

// TestValidateCorpusEmbedCoverage pins the reconciliation of discovered
// declarations against the enrollment ledger: every rejection D2 names, plus
// the clean and the reasoned-exclusion passes.
func TestValidateCorpusEmbedCoverage(t *testing.T) {
	base := []corpusEmbedDecl{{"AlphaFS", "corpus.go", 7}, {"BetaFS", "corpus.go", 20}, {"version", "scalars.go", 5}}
	for _, tc := range []struct {
		name     string
		declared []corpusEmbedDecl
		covered  []string
		excluded map[string]string
		want     []string
	}{
		{name: "clean_without_exclusions",
			declared: base,
			covered:  []string{"AlphaFS", "BetaFS", "version"}},
		{name: "clean_with_a_reasoned_exclusion",
			declared: base,
			covered:  []string{"AlphaFS", "BetaFS"},
			excluded: map[string]string{"version": "embedded version string; nothing to walk"}},
		{name: "undeclared_enrollment_is_missing",
			declared: base,
			covered:  []string{"AlphaFS", "BetaFS"},
			want:     []string{"embed coverage: missing version (scalars.go:5); enroll its actual embed.FS or add a reasoned exclusion"}},
		{name: "covered_id_without_a_declaration_is_stale",
			declared: base,
			covered:  []string{"AlphaFS", "BetaFS", "RetiredFS"},
			excluded: map[string]string{"version": "embedded version string; nothing to walk"},
			want:     []string{"embed coverage: stale covered ID RetiredFS; no embed declaration has that name"}},
		{name: "exclusion_without_a_declaration_is_stale",
			declared: base,
			covered:  []string{"AlphaFS", "BetaFS"},
			excluded: map[string]string{"version": "embedded version string; nothing to walk", "OldFS": "retired"},
			want:     []string{"embed coverage: stale exclusion OldFS; no embed declaration has that name"}},
		{name: "duplicate_declaration_is_rejected",
			declared: append(slices.Clone(base), corpusEmbedDecl{"BetaFS", "corpus.go", 31}),
			covered:  []string{"AlphaFS", "BetaFS"},
			excluded: map[string]string{"version": "embedded version string; nothing to walk"},
			want:     []string{"embed coverage: duplicate declaration of BetaFS (corpus.go:31)"}},
		{name: "duplicate_covered_id_is_rejected",
			declared: base,
			covered:  []string{"AlphaFS", "BetaFS", "AlphaFS"},
			excluded: map[string]string{"version": "embedded version string; nothing to walk"},
			want:     []string{"embed coverage: duplicate covered ID AlphaFS"}},
		{name: "blank_declared_identifier_is_rejected",
			declared: append(slices.Clone(base), corpusEmbedDecl{"", "corpus.go", 40}),
			covered:  []string{"AlphaFS", "BetaFS"},
			excluded: map[string]string{"version": "embedded version string; nothing to walk"},
			want:     []string{"embed coverage: blank declared identifier (corpus.go:40)"}},
		{name: "blank_covered_id_is_rejected",
			declared: base,
			covered:  []string{"AlphaFS", "BetaFS", " "},
			excluded: map[string]string{"version": "embedded version string; nothing to walk"},
			want:     []string{"embed coverage: blank covered identifier"}},
		{name: "blank_exclusion_id_is_rejected",
			declared: base,
			covered:  []string{"AlphaFS", "BetaFS"},
			excluded: map[string]string{"version": "embedded version string; nothing to walk", "": "r"},
			want:     []string{"embed coverage: blank exclusion ID"}},
		{name: "covered_and_excluded_overlap_is_rejected",
			declared: base,
			covered:  []string{"AlphaFS", "BetaFS", "version"},
			excluded: map[string]string{"version": "embedded version string; nothing to walk"},
			want:     []string{"embed coverage: version is both covered and excluded; keep exactly one"}},
		{name: "blank_exclusion_reason_is_rejected",
			declared: base,
			covered:  []string{"AlphaFS", "BetaFS"},
			excluded: map[string]string{"version": "  "},
			want:     []string{"embed coverage: exclusion version has a blank reason"}},
		{name: "empty_discovery_is_rejected",
			covered: []string{"AlphaFS", "BetaFS"},
			want:    []string{"embed coverage: no embed declaration discovered; the source parser or corpus.go lost its embeds"}},
		{name: "empty_coverage_is_rejected",
			declared: base,
			want:     []string{"embed coverage: no covered root enrolled"}},
		{name: "diagnostics_are_sorted",
			// The two duplicate diagnostics come out of the declared slice in
			// Zulu-then-Alpha order, so an unsorted result is wrong
			// deterministically, not only by map-iteration chance.
			declared: []corpusEmbedDecl{
				{"ZuluFS", "z.go", 3}, {"ZuluFS", "z.go", 9},
				{"AlphaFS", "a.go", 3}, {"AlphaFS", "a.go", 9},
				{"BetaFS", "corpus.go", 20}, {"version", "scalars.go", 5}},
			covered: []string{"RetiredFS"},
			want: []string{
				"embed coverage: duplicate declaration of AlphaFS (a.go:9)",
				"embed coverage: duplicate declaration of ZuluFS (z.go:9)",
				"embed coverage: missing AlphaFS (a.go:3); enroll its actual embed.FS or add a reasoned exclusion",
				"embed coverage: missing BetaFS (corpus.go:20); enroll its actual embed.FS or add a reasoned exclusion",
				"embed coverage: missing ZuluFS (z.go:3); enroll its actual embed.FS or add a reasoned exclusion",
				"embed coverage: missing version (scalars.go:5); enroll its actual embed.FS or add a reasoned exclusion",
				"embed coverage: stale covered ID RetiredFS; no embed declaration has that name",
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := validateCorpusEmbedCoverage(tc.declared, tc.covered, tc.excluded); !slices.Equal(got, tc.want) {
				t.Errorf("diagnostics = %q, want %q", got, tc.want)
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

// staleCorpusExceptions returns, sorted, every key of exempt that hit does not
// contain: the entries no covered root used. Both tables go through it — file
// exceptions, where a hit is an excepted file that still violated a rule, and
// directory allowances, where a hit is an ancestor directory whose finding was
// relieved.
func staleCorpusExceptions(exempt map[string]string, hit map[string]bool) []string {
	var stale []string
	for k := range exempt {
		if !hit[k] {
			stale = append(stale, k)
		}
	}
	sort.Strings(stale)
	return stale
}

// corpusHygieneReport renders violations as the real-root failure message: ""
// when there is nothing to report, otherwise the count header, one line per
// violation sorted by path, then reason, then filesystem label, and the
// remediation. The caller's slice is left in its own order.
func corpusHygieneReport(found []corpusHygieneViolation) string {
	if len(found) == 0 {
		return ""
	}
	sorted := slices.Clone(found)
	slices.SortStableFunc(sorted, func(a, b corpusHygieneViolation) int {
		if c := strings.Compare(a.path, b.path); c != 0 {
			return c
		}
		if c := strings.Compare(a.reason, b.reason); c != 0 {
			return c
		}
		return strings.Compare(a.fsys, b.fsys)
	})
	var b strings.Builder
	fmt.Fprintf(&b, "%d ignored-artifact path(s) in the covered embedded filesystems (sorted):\n", len(sorted))
	for _, v := range sorted {
		fmt.Fprintf(&b, "  %s: %s [%s]\n", v.path, v.reason, v.fsys)
	}
	b.WriteString(corpusHygieneRemediation)
	return b.String()
}

// scanCorpusHygiene walks fsys from root and classifies every FILE with
// corpusHygieneReasons. A malformed allowance aborts before anything is
// walked. The walk surfaces every read error instead of skipping it — a
// subtree that cannot be read must fail, not pass unseen.
//
// One shared allowance table is passed to every root's walk, so only a key
// carrying THIS root's prefix is this walk's to validate. A key under another
// root is never matched here; a key under no root at all can never be matched
// anywhere, and both are reported by the caller's stale check once every root
// has been walked.
//
// File exceptions are consulted by exact embedded path only, AFTER
// classification: a file the rules accept records no hit even when it is
// listed, so an entry for a clean file is reported stale, and a directory
// entry is never looked up as a file, so an exception can never exempt a
// subtree.
//
// An allowance is recorded as used only when a walked file sits beneath the
// allowance directory and the classifier relieved that ancestor's underscore
// finding for it. The credit is positional (corpusRelievedComponents), so a
// nested directory repeating an allowed ancestor's name — still rejected on
// its own — cannot hide the ancestor's use.
func scanCorpusHygiene(fsys fs.FS, name, root string, exempt, allowed map[string]string) (corpusHygieneScan, error) {
	var scan corpusHygieneScan
	for key, reason := range allowed {
		if strings.TrimSpace(reason) == "" {
			return scan, fmt.Errorf("malformed corpus underscore-directory allowance %q: blank reason", key)
		}
		if strings.HasPrefix(key, root+"/") && path.Clean(key) != key {
			return scan, fmt.Errorf("malformed corpus underscore-directory allowance %q: not an exact directory path under %s", key, root)
		}
	}
	used := map[string]bool{}
	err := fs.WalkDir(fsys, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		scan.files++
		rel := strings.TrimPrefix(p, root+"/")
		reasons := corpusHygieneReasons(root, rel, allowed)
		relieved := corpusRelievedComponents(root, rel, allowed)
		for dir := path.Dir(p); strings.HasPrefix(dir, root+"/"); dir = path.Dir(dir) {
			if relieved[dir] && !used[dir] {
				used[dir] = true
				scan.ahit = append(scan.ahit, dir)
			}
		}
		if len(reasons) == 0 {
			return nil
		}
		if _, ok := exempt[p]; ok {
			scan.exhit = append(scan.exhit, p)
			return nil
		}
		scan.found = append(scan.found, corpusHygieneViolation{fsys: name, path: p, reason: strings.Join(reasons, "; ")})
		return nil
	})
	return scan, err
}

// underscoreFinding is the violation text for one underscore-prefixed path
// component.
func underscoreFinding(comp string) string {
	return fmt.Sprintf("underscore-prefixed path component %q", comp)
}

// corpusRelievedComponents returns, keyed by their full embedded paths, the
// components of the root-relative path rel whose underscore finding the
// allowance table relieves: an underscore-prefixed DIRECTORY (never the last
// component) whose embedded path is a key of allowed. It is the one
// definition of "relieved": corpusHygieneReasons drops exactly these findings
// and the walker credits exactly these allowances as used, so a nested
// component repeating an allowed ancestor's name is never mistaken for it.
func corpusRelievedComponents(root, rel string, allowed map[string]string) map[string]bool {
	var relieved map[string]bool
	parts := strings.Split(rel, "/")
	embedded := root
	for i, comp := range parts {
		embedded += "/" + comp
		if i < len(parts)-1 && strings.HasPrefix(comp, "_") {
			if _, ok := allowed[embedded]; ok {
				if relieved == nil {
					relieved = map[string]bool{}
				}
				relieved[embedded] = true
			}
		}
	}
	return relieved
}

// corpusHygieneReasons returns every hygiene rule the root-relative FILE path
// rel violates, or nil when it is clean. The rules are closed and
// deterministic:
//
//   - any "/"-separated component that begins with "_" — scratch or cache
//     directories such as _scratch and __pycache__, and underscore-prefixed
//     file names alike — unless that component is a DIRECTORY whose full
//     embedded path (root plus its ancestors) is a key of allowed. The relief
//     is exact and per component: a longer sibling name, the same name at any
//     other location, a nested underscore directory and the file's own name
//     all stay violations;
//   - a base name ending in one of corpusBytecodeSuffixes (.pyc / .pyo),
//     compared case-sensitively.
//
// Ordinary dot components (.opencode, .local, .gitkeep) and an underscore that
// does not lead its component (my_file.py) are legitimate: they are the reason
// the embed directives carry `all:` in the first place.
func corpusHygieneReasons(root, rel string, allowed map[string]string) []string {
	var reasons []string
	relieved := corpusRelievedComponents(root, rel, allowed)
	parts := strings.Split(rel, "/")
	embedded := root
	for _, comp := range parts {
		embedded += "/" + comp
		if !strings.HasPrefix(comp, "_") || relieved[embedded] {
			continue
		}
		reasons = append(reasons, underscoreFinding(comp))
	}
	base := path.Base(rel)
	for _, suffix := range corpusBytecodeSuffixes {
		if strings.HasSuffix(base, suffix) {
			reasons = append(reasons, fmt.Sprintf("Python bytecode suffix %q", suffix))
		}
	}
	return reasons
}

// corpusSourceFiles lists the immediate non-test .go files of a module root,
// build-constrained files included. Test files, other file types and
// subdirectories are out of scope: this inventory covers the embeds of the
// shipped root package only.
func corpusSourceFiles(sourceFS fs.FS) ([]string, error) {
	entries, err := fs.ReadDir(sourceFS, ".")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if name := e.Name(); !e.IsDir() && strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
			names = append(names, name)
		}
	}
	return names, nil
}

// discoverCorpusEmbeds inventories every //go:embed directive in the source
// files corpusSourceFiles lists and returns, in file-then-source order, the
// variable each one declares. A variable carrying several directives is
// enrolled once, at its first directive. Variables are told apart by their
// declaration, not by their name, so two files declaring the same name both
// reach validateCorpusEmbedCoverage, which rejects the duplicate. The
// variable's TYPE is not filtered: an embedded string or []byte is a
// declaration too, so a future scalar has to be enrolled or excluded by name
// instead of disappearing. Patterns are not interpreted and no filesystem
// root is inferred from them.
//
// Nothing is skipped silently: a file that cannot be read or parsed, or a
// directive whose variable cannot be identified, is an error.
func discoverCorpusEmbeds(sourceFS fs.FS) ([]corpusEmbedDecl, error) {
	names, err := corpusSourceFiles(sourceFS)
	if err != nil {
		return nil, fmt.Errorf("embed discovery: read .: %w", err)
	}
	fset := token.NewFileSet()
	var decls []corpusEmbedDecl
	for _, name := range names {
		src, err := fs.ReadFile(sourceFS, name)
		if err != nil {
			return nil, fmt.Errorf("embed discovery: read %s: %w", name, err)
		}
		file, err := parser.ParseFile(fset, name, src, parser.ParseComments)
		if err != nil {
			return nil, fmt.Errorf("embed discovery: parse %s: %w", name, err)
		}
		seen := map[token.Pos]bool{}
		for _, group := range file.Comments {
			for _, c := range group.List {
				if !isEmbedDirective(c.Text) {
					continue
				}
				pos := fset.Position(c.Pos())
				spec := embedDirectiveVar(fset, src, file, c)
				if spec == nil {
					return nil, fmt.Errorf("embed discovery: unsupported or ambiguous directive-to-identifier association at %s:%d", pos.Filename, pos.Line)
				}
				if seen[spec.Names[0].Pos()] {
					continue
				}
				seen[spec.Names[0].Pos()] = true
				decls = append(decls, corpusEmbedDecl{name: spec.Names[0].Name, file: pos.Filename, line: pos.Line})
			}
		}
	}
	return decls, nil
}

// isEmbedDirective reports whether the line-comment text is an embed
// directive: the keyword alone, or the keyword followed by a space or a tab.
// Those are the forms the toolchain reads (the compiler takes the keyword or
// a space after it; go/build, which go list uses, takes a space or a tab). A
// comment that merely begins with the keyword — //go:embedded, //go:embed*.txt
// — is a lookalike the toolchain ignores, so it is ignored here too.
func isEmbedDirective(text string) bool {
	return text == "//go:embed" || strings.HasPrefix(text, "//go:embed ") || strings.HasPrefix(text, "//go:embed\t")
}

// embedDirectiveVar returns the single package-level variable declaration the
// //go:embed comment c belongs to, or nil when its placement has no supported
// association. The supported placement is the one embed documents — the
// directive is the first thing on its line and sits in the doc comment of a
// var declaration, blank lines and // comments allowed in between: it binds
// to the first top-level declaration after it, or — when written INSIDE a
// grouped var declaration — to the next spec of that group. Anything else (a
// const, type, import or function, a spec naming several variables, a
// directive after the last spec, one above a whole var group, which names no
// single variable, or one trailing another declaration on the same line) is
// unsupported.
//
// So is a directive written inside an EARLIER spec of the group, in a
// function or composite literal. The compiler attaches a directive to the
// next var spec that starts and reports it as misplaced when a statement or
// another form intervenes first, so where such a directive ends up depends on
// what follows it. That is not modelled here: the directive is refused rather
// than guessed at. So is one written BEFORE the package clause, which the
// compiler reports as misplaced too: it belongs to no variable.
func embedDirectiveVar(fset *token.FileSet, src []byte, file *ast.File, c *ast.Comment) *ast.ValueSpec {
	if c.Pos() < file.Package {
		return nil // written before the package clause
	}
	if !corpusCommentStartsLine(src, fset.PositionFor(c.Pos(), false)) {
		return nil
	}
	for _, decl := range file.Decls {
		if decl.End() <= c.Pos() {
			continue
		}
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			return nil
		}
		var spec *ast.ValueSpec
		switch {
		case !gen.Lparen.IsValid():
			if gen.Pos() > c.End() {
				spec = gen.Specs[0].(*ast.ValueSpec)
			}
		case c.Pos() > gen.Lparen:
			for _, s := range gen.Specs {
				if s.Pos() > c.End() {
					spec = s.(*ast.ValueSpec)
					break
				}
				if c.End() <= s.End() {
					return nil // written inside an earlier spec of the group
				}
			}
		}
		if spec == nil || len(spec.Names) != 1 {
			return nil
		}
		return spec
	}
	return nil
}

// corpusCommentStartsLine reports whether the comment at the raw source
// position pos is the first thing on its line, leading whitespace aside. The
// compiler accepts a directive only there: its scanner reports one that
// follows anything else on the line as a misplaced directive, so such a
// comment cannot belong to the declaration on the next line.
func corpusCommentStartsLine(src []byte, pos token.Position) bool {
	start := pos.Offset - (pos.Column - 1)
	return start >= 0 && start <= pos.Offset && strings.TrimSpace(string(src[start:pos.Offset])) == ""
}

// validateCorpusEmbedCoverage reconciles the discovered declarations with the
// enrollment ledger and returns the sorted diagnostics; none means the ledger
// matches the source. Every declaration must be covered or carry a reasoned
// exclusion, and every covered or excluded ID must still be declared. It
// compares names only: whether a covered name really holds the right
// filesystem and root stays a review responsibility.
func validateCorpusEmbedCoverage(declared []corpusEmbedDecl, covered []string, excluded map[string]string) []string {
	var diags []string
	if len(declared) == 0 {
		return []string{"embed coverage: no embed declaration discovered; the source parser or corpus.go lost its embeds"}
	}
	if len(covered) == 0 {
		return []string{"embed coverage: no covered root enrolled"}
	}
	byName := map[string]corpusEmbedDecl{}
	for _, d := range declared {
		if strings.TrimSpace(d.name) == "" {
			diags = append(diags, fmt.Sprintf("embed coverage: blank declared identifier (%s:%d)", d.file, d.line))
			continue
		}
		if _, dup := byName[d.name]; dup {
			diags = append(diags, fmt.Sprintf("embed coverage: duplicate declaration of %s (%s:%d)", d.name, d.file, d.line))
			continue
		}
		byName[d.name] = d
	}
	isCovered := map[string]bool{}
	for _, id := range covered {
		if strings.TrimSpace(id) == "" {
			diags = append(diags, "embed coverage: blank covered identifier")
			continue
		}
		if isCovered[id] {
			diags = append(diags, fmt.Sprintf("embed coverage: duplicate covered ID %s", id))
			continue
		}
		isCovered[id] = true
	}
	for id := range excluded {
		if strings.TrimSpace(id) == "" {
			diags = append(diags, "embed coverage: blank exclusion ID")
			continue
		}
		if _, ok := byName[id]; !ok {
			diags = append(diags, fmt.Sprintf("embed coverage: stale exclusion %s; no embed declaration has that name", id))
		}
	}
	for name, d := range byName {
		_, cov := isCovered[name]
		reason, excl := excluded[name]
		switch {
		case cov && excl:
			diags = append(diags, fmt.Sprintf("embed coverage: %s is both covered and excluded; keep exactly one", name))
		case excl && strings.TrimSpace(reason) == "":
			diags = append(diags, fmt.Sprintf("embed coverage: exclusion %s has a blank reason", name))
		case !cov && !excl:
			diags = append(diags, fmt.Sprintf("embed coverage: missing %s (%s:%d); enroll its actual embed.FS or add a reasoned exclusion", name, d.file, d.line))
		}
	}
	for id := range isCovered {
		if _, ok := byName[id]; !ok {
			diags = append(diags, fmt.Sprintf("embed coverage: stale covered ID %s; no embed declaration has that name", id))
		}
	}
	sort.Strings(diags)
	return diags
}
