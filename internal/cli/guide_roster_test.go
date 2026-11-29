package cli

// guide_roster_test.go — the installed-phase commit-review selector step of
// `guide` (and of the install/update footers through printNextStepsFooter)
// must be driven by the real roster state (Handoff H2, diagnostics slice):
// under a compiled roster it names the seats that inherit the session model
// and never claims a refusal for them; without the fallback it names the
// ACTIVE seats of the roster (declared seats included, not a hardcoded a..d);
// on the legacy two-file path it keeps today's wording and labels a..d as the
// shipped default; and it disappears once every active seat is covered.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	corpus "github.com/vhqtvn/vh-agent-harness"
	"github.com/vhqtvn/vh-agent-harness/internal/jsonc"
	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
)

func guideSteps(root string) string {
	return strings.Join(nextSteps(detectHarnessState(root)), "\n")
}

// seedSelector writes a model id into one seat's legacy selector under root.
func seedSelector(t *testing.T, root, id, model string) {
	t.Helper()
	p := selectorPath(root, id)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir selector dir: %v", err)
	}
	if err := os.WriteFile(p, []byte(model+"\n"), 0o644); err != nil {
		t.Fatalf("write selector %s: %v", id, err)
	}
}

// seedEmptySelector leaves one seat's legacy selector EMPTY the way `update`
// seeds it: a zero-byte file (what config-refs counts as empty).
func seedEmptySelector(t *testing.T, root, id string) {
	t.Helper()
	p := selectorPath(root, id)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir selector dir: %v", err)
	}
	if err := os.WriteFile(p, nil, 0o644); err != nil {
		t.Fatalf("write empty selector %s: %v", id, err)
	}
}

// With a compiled roster and the session-model fallback selected, the step
// says which seats inherit the session model and that no selector is needed
// for them. It never claims the orchestrator refuses every dispatch.
func TestGuideRoster_CompiledWithFallbackSaysInheritAndNoRefusal(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	adoptRoster(t, root, fallbackCapLine, "")

	steps := guideSteps(root)
	for _, want := range []string{
		"Reviewer seat(s) commit-reviewer-a, commit-reviewer-b, commit-reviewer-c, commit-reviewer-d bind no model in the compiled roster and inherit the session model",
		"the session-model fallback is selected",
		"the review must disclose that by seat — it is NOT a multi-model review",
		"no selector is needed for them",
		resolver.RepoRosterDeclRelPath,
		"then restart opencode — a running session keeps the model bindings it loaded at startup",
	} {
		if !strings.Contains(steps, want) {
			t.Errorf("guide must contain %q; steps:\n%s", want, steps)
		}
	}
	for _, banned := range []string{"refuses every dispatch", "needs reviewer models", "`commit-reviewer-a` through"} {
		if strings.Contains(steps, banned) {
			t.Errorf("guide must not contain %q under the fallback; steps:\n%s", banned, steps)
		}
	}
	// The footer (install/update) says the same.
	var buf bytes.Buffer
	printNextStepsFooter(&buf, root)
	if !strings.Contains(buf.String(), "inherit the session model") || strings.Contains(buf.String(), "refuses every dispatch") {
		t.Errorf("the next-steps footer must carry the inheritance step and no refusal; footer:\n%s", buf.String())
	}
}

// Without the fallback, the step names the ACTIVE seats of the compiled
// roster — a declared seat included, an inactive shipped seat left out —
// instead of a hardcoded a..d.
func TestGuideRoster_CompiledWithoutFallbackNamesTheActiveSeatsOfTheRoster(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	writeRepoRoster(t, root, `{"reviewers":{"commit-reviewer-d":{"active":false},"commit-reviewer-sec-audit":{}}}`+"\n")
	adoptRoster(t, root, "", "")

	steps := guideSteps(root)
	for _, want := range []string{
		"Commit review needs reviewer models before it will run under the compiled roster (" + resolver.RosterArtifactRelPath + ")",
		"`.local/config/agent-model/commit-reviewer-a`",
		"`.local/config/agent-model/commit-reviewer-sec-audit`",
		"refuses every dispatch while an ACTIVE seat bound to a selector has an empty one",
		"declare a `model` string for the seat in " + resolver.RepoRosterDeclRelPath,
		"then restart opencode",
	} {
		if !strings.Contains(steps, want) {
			t.Errorf("guide must contain %q; steps:\n%s", want, steps)
		}
	}
	banned := []string{"`.local/config/agent-model/commit-reviewer-d`", "session model", "SHIPPED DEFAULT"}
	for _, b := range banned {
		if strings.Contains(steps, b) {
			t.Errorf("guide must not contain %q (seat d is inactive; no fallback is selected); steps:\n%s", b, steps)
		}
	}
}

// Once every active seat is covered the step is not printed at all — on both
// the fallback path (seats re-bound to configured selectors) and the
// selector path.
func TestGuideRoster_NoStepWhenEveryActiveSeatIsCovered(t *testing.T) {
	for name, caps := range map[string]string{
		"with the fallback":    fallbackCapLine,
		"without the fallback": "",
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			isolateUserRoster(t)
			adoptRoster(t, root, caps, "")
			if !strings.Contains(guideSteps(root), "commit-reviewer-") {
				t.Fatalf("fixture guard: the reviewer step must be present while the seats are unconfigured; steps:\n%s", guideSteps(root))
			}
			for _, id := range []string{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d"} {
				seedSelector(t, root, id, "some-model")
			}
			if out, err := seamUpdateOut(t, root); err != nil {
				t.Fatalf("update after seeding the selectors: %v\n%s", err, out)
			}
			steps := guideSteps(root)
			for _, banned := range []string{"agent-model/commit-reviewer-", "Commit review needs reviewer models", "Reviewer seat(s)", "inherit the session model"} {
				if strings.Contains(steps, banned) {
					t.Errorf("every active seat is covered, so the step must be omitted; found %q; steps:\n%s", banned, steps)
				}
			}
			var buf bytes.Buffer
			printNextStepsFooter(&buf, root)
			if strings.Contains(buf.String(), "agent-model/commit-reviewer-") {
				t.Errorf("the footer must omit the step too; footer:\n%s", buf.String())
			}
		})
	}
}

// legacyGuideRoot is the two-file fixture of the pre-existing guide test: an
// installed repo with the reviewer panel rendered and NO compiled roster.
func legacyGuideRoot(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	vh := filepath.Join(dir, ".vh-agent-harness")
	if err := os.MkdirAll(vh, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vh, "run-shape.yml"),
		[]byte("run_shape_version: \"0.1\"\nruntime:\n  backend: host-shell\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	leaf := filepath.Join(dir, ".opencode", "agents", "commit-reviewer-a.md")
	if err := os.MkdirAll(filepath.Dir(leaf), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(leaf, []byte("# leaf\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// On the legacy path (no compiled roster) the wording is today's, with the
// a..d range labelled as the shipped default rather than a fixed pool; a
// partially covered roster lists only the seats still missing.
func TestGuideRoster_LegacyPathLabelsTheShippedDefaultAndListsWhatIsMissing(t *testing.T) {
	dir := legacyGuideRoot(t)

	steps := guideSteps(dir)
	for _, want := range []string{
		"`.local/config/agent-model/commit-reviewer-a` through `commit-reviewer-d`",
		"are the SHIPPED DEFAULT active seats of " + resolver.ShippedBaseRelPath,
		"a legacy override in " + resolver.LegacyOverrideRelPath + " or a compiled roster can change that), not a fixed pool",
	} {
		if !strings.Contains(steps, want) {
			t.Errorf("legacy guide must contain %q; steps:\n%s", want, steps)
		}
	}
	if strings.Contains(steps, "session model") {
		t.Errorf("the legacy path must not describe a session-model fallback; steps:\n%s", steps)
	}

	// Three of four covered: only the missing seat is listed, seat by seat.
	for _, id := range []string{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c"} {
		seedSelector(t, dir, id, "some-model")
	}
	steps = guideSteps(dir)
	if !strings.Contains(steps, "write a model id into `.local/config/agent-model/commit-reviewer-d` (one file per ACTIVE seat") {
		t.Errorf("a partially covered roster must list only the missing seat; steps:\n%s", steps)
	}
	if strings.Contains(steps, "agent-model/commit-reviewer-a`") || strings.Contains(steps, "agent-model/commit-reviewer-b`") {
		t.Errorf("a covered seat must not be named as a file to write; steps:\n%s", steps)
	}

	// Fully covered: no step.
	seedSelector(t, dir, "commit-reviewer-d", "some-model")
	if steps = guideSteps(dir); strings.Contains(steps, "agent-model/commit-reviewer-") {
		t.Errorf("every active seat is covered, so the legacy step must be omitted; steps:\n%s", steps)
	}
}

// writeShippedMinimalRecipe writes the SHIPPED minimal 2+1 legacy override
// (the //_recipe_minimal_2plus1 object of the examples recipe) as the legacy
// override of dir — a tiers-only document with no panel section, exactly as
// the recipe tells an operator to copy it.
func writeShippedMinimalRecipe(t *testing.T, dir string) {
	t.Helper()
	index, _, err := exampleIndex()
	if err != nil {
		t.Fatalf("example index: %v", err)
	}
	raw, ok := index[reviewTiersExamplePath]
	if !ok {
		t.Fatalf("the shipped examples carry no %s", reviewTiersExamplePath)
	}
	doc, err := jsonc.Parse(raw)
	if err != nil {
		t.Fatalf("the shipped %s does not parse: %v", reviewTiersExamplePath, err)
	}
	recipe, ok := doc["//_recipe_minimal_2plus1"].(map[string]any)
	if !ok {
		t.Fatalf("the shipped %s carries no //_recipe_minimal_2plus1 object", reviewTiersExamplePath)
	}
	if _, hasPanel := recipe["panel"]; hasPanel {
		t.Fatalf("fixture guard: the minimal recipe was expected to carry tiers only")
	}
	body, err := json.MarshalIndent(recipe, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, filepath.FromSlash(resolver.LegacyOverrideRelPath))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, append(body, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A tiers-only legacy override (the shipped minimal 2+1 recipe) is a complete
// roster for the reference loader: it needs no panel section. The legacy step
// must therefore name a, b and c only — never the inactive seat d — and
// disappear once a, b and c are configured while d's selector stays empty.
func TestGuideRoster_TiersOnlyLegacyOverrideDrivesTheLegacyActiveSeats(t *testing.T) {
	dir := legacyGuideRoot(t)
	writeShippedMinimalRecipe(t, dir)

	steps := guideSteps(dir)
	wantSubstrings(t, "guide", steps, []string{
		"write a model id into `.local/config/agent-model/commit-reviewer-a`, `.local/config/agent-model/commit-reviewer-b`, " +
			"`.local/config/agent-model/commit-reviewer-c` (one file per ACTIVE seat",
		"The ACTIVE seats come from " + resolver.ShippedBaseRelPath + " merged with the legacy override in " + resolver.LegacyOverrideRelPath,
		"an override that restates only `tiers` is complete and needs no panel section",
		"the unconfigured ones are: commit-reviewer-a, commit-reviewer-b, commit-reviewer-c.",
	})
	bannedSubstrings(t, "guide", steps, []string{
		"agent-model/commit-reviewer-d`",
		"SHIPPED DEFAULT active seats",
		"the unconfigured ones are: commit-reviewer-a, commit-reviewer-b, commit-reviewer-c, commit-reviewer-d",
	})

	// a, b and c configured; d's selector exists and stays EMPTY — the seat
	// is inactive under the override, so nothing may demand a model for it.
	for _, id := range []string{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c"} {
		seedSelector(t, dir, id, "some-model")
	}
	seedEmptySelector(t, dir, "commit-reviewer-d")
	steps = guideSteps(dir)
	bannedSubstrings(t, "guide", steps, []string{"agent-model/commit-reviewer-", "Commit review needs reviewer models", "reviewer models"})
	var buf bytes.Buffer
	printNextStepsFooter(&buf, dir)
	bannedSubstrings(t, "footer", buf.String(), []string{"agent-model/commit-reviewer-", "Commit review needs reviewer models"})
}

// The additive merge is the loader's: nested objects merge key-by-key with
// the override winning, arrays and scalars are replaced wholesale. An
// override that restates `tiers` and only ONE panel.leaf_roles entry keeps
// every other base entry; an override in a non-regular entry (a directory)
// is not consulted at all, as `Path.is_file()` decides for the loader.
func TestGuideRoster_LegacyActiveSeatsFollowTheLoaderMerge(t *testing.T) {
	dir := legacyGuideRoot(t)
	// No base and no override: the shipped default a..d.
	st := loadLegacyRoster(dir)
	if !st.loadable() || !isShippedDefaultSeats(st.active) || st.overridden {
		t.Errorf("without roster files the shipped default a..d applies: %+v", st)
	}
	writeShippedMinimalRecipe(t, dir)
	if st = loadLegacyRoster(dir); !st.loadable() || strings.Join(st.active, ",") != "commit-reviewer-a,commit-reviewer-b,commit-reviewer-c" || !st.overridden {
		t.Errorf("the tiers-only override must name a, b, c: %+v", st)
	}
	// A directory at the override path is not a file: not consulted.
	p := filepath.Join(dir, filepath.FromSlash(resolver.LegacyOverrideRelPath))
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if st = loadLegacyRoster(dir); st.overridden || !st.loadable() {
		t.Errorf("a directory at the override path must not count as an override: %+v", st)
	}
}

// A two-file roster the reference loader RAISES on is never swapped for the
// other file or for the shipped seats: `guide` says the legacy roster cannot
// be loaded, naming the file and the fix — for a file that is not JSON, for
// a document the loader's parser refuses. A MISSING override or base stays
// the advisory shipped default (absence is not a parse error). The shipped
// BASE has its own test, because its remedy follows the entry kind
// (TestGuideRoster_LegacyBaseRemedyFollowsTheEntryKind). (The roster rules
// of validate_roster — unknown leaf, generalist floor, capacity — need a
// panel section, so they are exercised over the shipped base in
// TestLegacyRoster_ParityWithTheReferenceLoader; this fixture carries no
// base.)
func TestGuideRoster_UnloadableLegacyRosterIsACannotRunStep(t *testing.T) {
	const overrideRel = resolver.LegacyOverrideRelPath
	const head = "Commit review cannot run: the legacy roster cannot be loaded — " + overrideRel + " ("
	const tail = ") — the review consumers refuse to dispatch on it; fix the file or remove it — the harness never writes it; then restart opencode"
	cases := []struct {
		name   string
		body   string
		reason string
	}{
		{"not JSON", "{not json", "it is not valid JSON: "},
		{"not an object", "[]\n", "it does not hold a JSON object"},
		{"JSONC comment (the loader reads strict JSON)", "{\n  // tiers only\n  \"tiers\": [{\"name\": \"solo\", \"leaves\": [\"commit-reviewer-b\"]}]\n}\n", "it is not valid JSON: "},
		{"unsupported aggregation", `{"tiers":[{"name":"free","leaves":["commit-reviewer-b","commit-reviewer-c"],"within_tier_aggregation":"hand-edited"}]}` + "\n",
			"the reference loader refuses the merged roster: unsupported within_tier_aggregation \"hand-edited\" in tiers[0]"},
		{"no active tier", `{"tiers":[]}` + "\n", "the reference loader refuses the merged roster: Config must have at least one active tier"},
		{"a disabled flag that is not a boolean", `{"tiers":[{"name":"free","leaves":["commit-reviewer-b","commit-reviewer-c"],"disabled":"no"}]}` + "\n",
			"the reference loader refuses the merged roster: tiers[0].disabled must be a boolean (it is a string)"},
		{"an incomplete leaf_roles entry", `{"tiers":[{"name":"free","leaves":["commit-reviewer-b","commit-reviewer-c"]}],"panel":{"leaf_roles":{"commit-reviewer-b":{"role":"r1_redundant"}}}}` + "\n",
			`the reference loader refuses the merged roster: panel.leaf_roles["commit-reviewer-b"] is incomplete: both 'role' and 'lens' are required on any present entry`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := legacyGuideRoot(t)
			p := filepath.Join(dir, filepath.FromSlash(overrideRel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			steps := guideSteps(dir)
			wantSubstrings(t, "guide", steps, []string{head + tc.reason, tail})
			bannedSubstrings(t, "guide", steps, []string{
				"SHIPPED DEFAULT", "agent-model/commit-reviewer-", "Commit review needs reviewer models", "No compiled roster is active here",
			})
			var buf bytes.Buffer
			printNextStepsFooter(&buf, dir)
			wantSubstrings(t, "footer", buf.String(), []string{"the legacy roster cannot be loaded — " + overrideRel})
		})
	}
}

// writeShippedBase writes body to the shipped base path of dir and returns it.
func writeShippedBase(t *testing.T, dir, body string) string {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(resolver.ShippedBaseRelPath))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// The shipped base is a managed file the render does NOT regenerate, so
// `update` never rewrites it, whatever is wrong at the path. The remedy for
// an unloadable base therefore follows the entry kind:
//
//   - a directory (or another non-regular entry): the managed write fails on
//     it and leaves it in place, so it is removed by hand first;
//   - a file that cannot be read: update reports it unreadable and writes
//     nothing, so its readability is restored (or it is removed) first;
//   - a file that reads but is not JSON: update preserves it as a consumer
//     edit, so it is never "run `update` to rewrite it".
//
// `vh-agent-harness accept-platform <base>` restores the shipped bytes in
// every case. The same remedy reaches doctor's config-refs clause through
// legacyRosterState.remedy (TestConfigRefs_LegacyBaseRemedyFollowsTheEntryKind).
func TestGuideRoster_LegacyBaseRemedyFollowsTheEntryKind(t *testing.T) {
	const base = resolver.ShippedBaseRelPath
	const head = "Commit review cannot run: the legacy roster cannot be loaded — " + base + " ("
	const refuse = ") — the review consumers refuse to dispatch on it; "
	const accept = "`vh-agent-harness accept-platform " + base + "`"
	cases := []struct {
		name   string
		plant  func(t *testing.T, dir string)
		reason string
		remedy string
	}{
		{"a directory at the base path", func(t *testing.T, dir string) {
			if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(base)), 0o755); err != nil {
				t.Fatal(err)
			}
		},
			"it is not a regular file (a directory))",
			"`vh-agent-harness update` cannot write over it — remove " + base + " by hand, then run " + accept + " to restore the shipped base"},
		{"a base that is not JSON", func(t *testing.T, dir string) { writeShippedBase(t, dir, "{not json") },
			"it is not valid JSON: ",
			"`vh-agent-harness update` does not rewrite it (a managed file whose bytes differ from the platform's is preserved) — run " + accept + " to restore the shipped base"},
		{"a base that cannot be read", func(t *testing.T, dir string) {
			if os.Geteuid() == 0 {
				t.Skip("permission bits do not restrict root")
			}
			p := writeShippedBase(t, dir, "{}\n")
			if err := os.Chmod(p, 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(p, 0o644) })
		},
			"it cannot be read (open ",
			"`vh-agent-harness update` does not rewrite a file it cannot read — restore its readability, or remove " + base + " by hand, then run " + accept + " (which has nothing to accept once the restored file already is the shipped base)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := legacyGuideRoot(t)
			tc.plant(t, dir)

			steps := guideSteps(dir)
			wantSubstrings(t, "guide", steps, []string{head + tc.reason, refuse + tc.remedy + "; then restart opencode"})
			// "run `update` to rewrite it" would leave every one of these
			// bases exactly where it is; "then run `update`" does not restore
			// a managed file the render does not regenerate.
			bannedSubstrings(t, "guide", steps, []string{
				"update` to rewrite it", "then run `vh-agent-harness update`", "fix the file or remove it",
				"SHIPPED DEFAULT", "agent-model/commit-reviewer-", "Commit review needs reviewer models", "No compiled roster is active here",
			})
			var buf bytes.Buffer
			printNextStepsFooter(&buf, dir)
			wantSubstrings(t, "footer", buf.String(), []string{tc.remedy})
			bannedSubstrings(t, "footer", buf.String(), []string{"update` to rewrite it", "then run `vh-agent-harness update`"})
		})
	}
}

// symlinkAt replaces path with a symbolic link to target (the caller removes
// the entry first). The test is skipped where symbolic links cannot be made.
func symlinkAt(t *testing.T, path, target string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("cannot create a symbolic link in this environment: %v", err)
	}
}

// A symbolic link at the artifact path is classified the way the reference
// loader's Path.is_file() classifies it, never by "any stat error is
// absence":
//
//   - a link that cannot be resolved (a loop): is_file() is false on ELOOP,
//     so a live review SKIPS the path and dispatches the legacy two-file
//     roster — the directory class, with the stat error named. It is not
//     absence: the managed write follows the link and fails, so the remedy
//     is removal by hand, never "run `update`" alone;
//   - a dangling link: is_file() is false on ENOENT and nothing is there to
//     write through — genuine absence, no NOTE at all;
//   - a link to a regular file: read as that file (control).
func TestGuideRoster_SymlinkAtTheArtifactPathIsClassifiedLikeTheLoaderDoes(t *testing.T) {
	const rel = resolver.RosterArtifactRelPath
	loopNote := func(root string) string {
		return "NOTE: " + rel + " is not a regular file (a symbolic link that cannot be resolved: " +
			(&fs.PathError{Op: "stat", Path: rosterArtifactPath(root), Err: syscall.ELOOP}).Error() + "), so the review consumers " +
			"skip it and a live review dispatches the LEGACY two-file roster; "
	}
	loopRemedy := func(profile string) string {
		if profile == "" {
			return "`vh-agent-harness update` cannot write over it — remove " + rel + " by hand, then run `vh-agent-harness update`, then restart opencode."
		}
		return "`vh-agent-harness update` does not touch it — remove " + rel + " by hand, then run `vh-agent-harness update`, then restart opencode."
	}
	cases := []struct {
		name    string
		profile string
		plant   func(t *testing.T, root string)
		want    []string
		banned  []string
	}{
		{"a loop, compiler selected", "", func(t *testing.T, root string) {
			// A link whose target is its own name is a loop. (The target is
			// resolved relative to the link's directory, so it must be the
			// bare name, never the repo-relative path.)
			replaceArtifactWithSymlink(t, root, filepath.Base(rel))
		}, nil, []string{"is missing", "Commit review cannot run under the compiled roster", "update` to rewrite", "update` replaces"}},
		{"a loop, compiler unselected", "profile: supervised\ncapabilities: [core/debate]\n", func(t *testing.T, root string) {
			// A link whose target is its own name is a loop. (The target is
			// resolved relative to the link's directory, so it must be the
			// bare name, never the repo-relative path.)
			replaceArtifactWithSymlink(t, root, filepath.Base(rel))
		}, nil, []string{"is missing", "Commit review cannot run under the compiled roster", "update` to rewrite", "update` replaces"}},
		{"a dangling link, compiler selected", "", func(t *testing.T, root string) {
			replaceArtifactWithSymlink(t, root, "no-such-roster.json")
		}, nil, []string{"not a regular file", "Commit review cannot run", "update` to rewrite", "update` replaces"}},
		{"a dangling link, compiler unselected", "profile: supervised\ncapabilities: [core/debate]\n", func(t *testing.T, root string) {
			replaceArtifactWithSymlink(t, root, "no-such-roster.json")
		}, nil, []string{"not a regular file", "Commit review cannot run", "update` to rewrite", "update` replaces"}},
		{"a link to the compiled roster (control)", "", func(t *testing.T, root string) {
			// The roster is moved beside its path and linked back: the
			// reader follows the link and reads the compiled roster.
			p := rosterArtifactPath(root)
			if err := os.Rename(p, p+".moved"); err != nil {
				t.Fatal(err)
			}
			symlinkAt(t, p, p+".moved")
		}, []string{"inherit the session model"}, []string{"not a regular file", "SHIPPED DEFAULT"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			isolateUserRoster(t)
			adoptRoster(t, root, fallbackCapLine, "")
			convergeRoster(t, root)
			if tc.profile != "" {
				writeProfile(t, root, tc.profile)
			}
			tc.plant(t, root)

			steps := guideSteps(root)
			want := tc.want
			if strings.Contains(tc.name, "a loop") {
				// The legacy step follows under the NOTE, exactly as for a
				// directory.
				want = []string{loopNote(root) + loopRemedy(tc.profile), "are the SHIPPED DEFAULT active seats of " + resolver.ShippedBaseRelPath}
			} else if strings.Contains(tc.name, "a dangling link") {
				want = []string{"are the SHIPPED DEFAULT active seats of " + resolver.ShippedBaseRelPath}
			}
			wantSubstrings(t, "guide", steps, want)
			bannedSubstrings(t, "guide", steps, tc.banned)
			var buf bytes.Buffer
			printNextStepsFooter(&buf, root)
			wantSubstrings(t, "footer", buf.String(), want)
			bannedSubstrings(t, "footer", buf.String(), tc.banned)
		})
	}
}

// replaceArtifactWithSymlink removes the artifact entry and puts a symbolic
// link at its path. A target equal to the artifact's own name is a loop.
func replaceArtifactWithSymlink(t *testing.T, root, target string) {
	t.Helper()
	p := rosterArtifactPath(root)
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	symlinkAt(t, p, target)
}

// A seat's selector that is THERE but cannot be read as a file is never
// treated as a blank one — on the legacy path and on the compiled path
// alike. The step claims only what the entry kind establishes: an entry that
// is not a regular file is a cannot-run step (the reference loader's
// preflight reports the model file as missing); a regular file this harness
// cannot open is reported as exactly that, with neither a refusal nor
// coverage claimed for a live review.
func TestGuideRoster_UnreadableSelectorIsNotTreatedAsBlank(t *testing.T) {
	const sel = resolver.LegacySelectorDir + "/commit-reviewer-b"
	const tail = "then restart opencode — `{file:}` model bindings are resolved at config load."
	cannotRun := func(root, cause string) string {
		return "Commit review cannot run: the model selector of ACTIVE seat(s) commit-reviewer-b is not a readable file — `" + sel + "` (" + cause +
			") — the reference loader reports a model file that is not a regular file as missing and refuses the dispatch; remove `" + sel +
			"` by hand, then write a model id into it (`vh-agent-harness update` cannot write over such an entry); " + tail
	}
	cannotSay := func(root, cause string) string {
		return "This guide cannot say whether commit review can run: the model selector of ACTIVE seat(s) commit-reviewer-b is a file this " +
			"harness cannot read — `" + sel + "` (" + cause + ") — this guide cannot tell whether it holds a model id; restore its readability, or " +
			"remove `" + sel + "` by hand and write a model id into it; " + tail
	}
	// removeSelectorEntry clears a seat's selector path (update seeds the
	// selectors EMPTY), so the case can plant its own entry there.
	removeSelectorEntry := func(t *testing.T, root, id string) string {
		t.Helper()
		p := selectorPath(root, id)
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	cases := []struct {
		name   string
		plant  func(t *testing.T, root string)
		want   func(root string) string
		banned []string
	}{
		{"a directory at the selector path", func(t *testing.T, root string) {
			p := removeSelectorEntry(t, root, "commit-reviewer-b")
			if err := os.Mkdir(p, 0o755); err != nil {
				t.Fatal(err)
			}
		}, func(root string) string {
			return cannotRun(root, (&fs.PathError{Op: "read", Path: selectorPath(root, "commit-reviewer-b"), Err: errors.New("is a directory")}).Error())
		}, []string{"Commit review needs reviewer models", "write a model id into the selector file of every named seat"}},
		{"a loop at the selector path", func(t *testing.T, root string) {
			p := removeSelectorEntry(t, root, "commit-reviewer-b")
			symlinkAt(t, p, filepath.Base(p))
		}, func(root string) string {
			return cannotRun(root, (&fs.PathError{Op: "stat", Path: selectorPath(root, "commit-reviewer-b"), Err: syscall.ELOOP}).Error())
		}, []string{"Commit review needs reviewer models", "write a model id into the selector file of every named seat"}},
		{"a file that cannot be read", func(t *testing.T, root string) {
			if os.Geteuid() == 0 {
				t.Skip("permission bits do not restrict root")
			}
			p := removeSelectorEntry(t, root, "commit-reviewer-b")
			if err := os.WriteFile(p, []byte("some-model\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(p, 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(p, 0o644) })
		}, func(root string) string {
			return cannotSay(root, (&fs.PathError{Op: "open", Path: selectorPath(root, "commit-reviewer-b"), Err: syscall.EACCES}).Error())
		}, []string{"Commit review needs reviewer models", "write a model id into the selector file of every named seat", "refuses the dispatch"}},
	}
	for name, setup := range map[string]func(t *testing.T) string{
		// The legacy path: no compiled roster, the shipped default a..d.
		"legacy path": func(t *testing.T) string { return legacyGuideRoot(t) },
		// The compiled path without the fallback: every active seat is
		// bound to a selector.
		"compiled path": func(t *testing.T) string {
			root := t.TempDir()
			isolateUserRoster(t)
			adoptRoster(t, root, "", "")
			if !rosterArtifactExists(root) {
				t.Fatal("fixture guard: the compiled roster must be on disk")
			}
			return root
		},
	} {
		for _, tc := range cases {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				root := setup(t)
				tc.plant(t, root)

				steps := guideSteps(root)
				wantSubstrings(t, "guide", steps, []string{tc.want(root)})
				bannedSubstrings(t, "guide", steps, tc.banned)
				var buf bytes.Buffer
				printNextStepsFooter(&buf, root)
				wantSubstrings(t, "footer", buf.String(), []string{tc.want(root)})
				bannedSubstrings(t, "footer", buf.String(), tc.banned)
			})
		}
	}
}

// A compiled artifact on disk that does not satisfy the consumer contract is
// never coverage: the reference loader raises on it, so no seat inherits and
// no selector step is swapped for the legacy wording.
func TestGuideRoster_InvalidCompiledArtifactIsNeverTreatedAsCovered(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	adoptRoster(t, root, fallbackCapLine, "")
	convergeRoster(t, root)
	if !strings.Contains(guideSteps(root), "inherit the session model") {
		t.Fatalf("fixture guard: the fallback step must be present first; steps:\n%s", guideSteps(root))
	}
	editRosterArtifact(t, root, func(doc map[string]any) {
		seatDoc(doc, "commit-reviewer-a")["model"] = map[string]any{"binding": "literal", "value": ""}
	})
	step, needed := reviewerModelStep(root)
	if !needed {
		t.Fatalf("an invalid artifact must produce a step")
	}
	wantSubstrings(t, "guide step", step, []string{
		"Commit review cannot run under the compiled roster: " + resolver.RosterArtifactRelPath + " on disk is not a readable compiled roster",
		"seat \"commit-reviewer-a\" has a literal binding without a model value",
		// The reader's error already names the refusal and the remedy; the
		// step adds the restart advice without repeating the refusal.
		"the review consumers refuse to dispatch it — re-run `vh-agent-harness update`) — run `vh-agent-harness update` to rewrite it, then restart opencode",
	})
	bannedSubstrings(t, "guide step", step, []string{"inherit the session model", "no selector is needed", "SHIPPED DEFAULT", "refuses every dispatch while an ACTIVE seat", "refuse to dispatch on it"})

	// A bare parse error names neither the refusal nor the remedy, so the
	// step itself carries the refusal clause.
	if err := os.WriteFile(rosterArtifactPath(root), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if step, needed = reviewerModelStep(root); !needed {
		t.Fatalf("an unparseable artifact must produce a step")
	}
	wantSubstrings(t, "guide step (unparseable)", step, []string{
		"is not a readable compiled roster",
		"not valid JSON",
		"— the review consumers refuse to dispatch on it; run `vh-agent-harness update` to rewrite it, then restart opencode",
	})
	convergeRoster(t, root)

	// A seat id outside the reviewer-id grammar (here: one carrying a line
	// break) is rejected the same way.
	convergeRoster(t, root)
	editRosterArtifact(t, root, func(doc map[string]any) {
		seatDoc(doc, "commit-reviewer-a")["id"] = "commit-reviewer-a\n    forged PASS x"
	})
	if step, needed = reviewerModelStep(root); !needed || !strings.Contains(step, "is not a reviewer agent id") {
		t.Errorf("a seat id outside the grammar must be rejected, never covered; step %q needed=%v", step, needed)
	}
}

// A non-file entry (a directory) at the artifact path is skipped by the
// reference loader, so a live review dispatches the LEGACY two-file roster.
// The step says so instead of implying a compiled roster is in force. And
// `update` never writes over such an entry (the live write fails and the run
// is reported incomplete) — with the compiler selected or not — so the step
// never prescribes it as the remedy: the entry is removed by hand first.
func TestGuideRoster_DirectoryAtTheArtifactPathSaysTheLegacyRosterDispatches(t *testing.T) {
	const rel = resolver.RosterArtifactRelPath
	for name, profile := range map[string]string{
		"compiler selected":   "",
		"compiler unselected": "profile: supervised\ncapabilities: [core/debate]\n",
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			isolateUserRoster(t)
			adoptRoster(t, root, fallbackCapLine, "")
			convergeRoster(t, root)
			if profile != "" {
				writeProfile(t, root, profile)
			}
			replaceArtifactWithDirectory(t, root)

			remedy := "`vh-agent-harness update` does not touch it — remove " + rel + " by hand, then run `vh-agent-harness update`, then restart opencode"
			if profile == "" {
				remedy = "`vh-agent-harness update` cannot write over it — remove " + rel + " by hand, then run `vh-agent-harness update`, then restart opencode"
			}
			steps := guideSteps(root)
			wantSubstrings(t, "guide", steps, []string{
				"NOTE: " + rel + " is not a regular file (a directory), so the review consumers skip it and a live review dispatches the LEGACY two-file roster; " + remedy + ".",
				"are the SHIPPED DEFAULT active seats of " + resolver.ShippedBaseRelPath,
			})
			bannedSubstrings(t, "guide", steps, []string{"inherit the session model", "Commit review cannot run under the compiled roster", "update` to rewrite", "update` replaces"})
			var buf bytes.Buffer
			printNextStepsFooter(&buf, root)
			wantSubstrings(t, "footer", buf.String(), []string{remedy})
			bannedSubstrings(t, "footer", buf.String(), []string{"update` to rewrite", "update` replaces"})
		})
	}
}

// A compiled artifact that outlives its capability (the profile dropped
// core/review-roster and `update` did not run) is still what a live review
// reads: the installed-phase step keeps the COMPILED wording and names the
// declared seat. Once `update` retires the artifact the legacy wording
// returns.
func TestGuideRoster_StaleCompiledRosterAfterDeselectionNamesTheDeclaredSeat(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	writeRepoRoster(t, root, `{"reviewers":{"commit-reviewer-sec-audit":{}}}`+"\n")
	adoptRoster(t, root, "", "")
	convergeRoster(t, root)
	writeProfile(t, root, "profile: supervised\ncapabilities: [core/debate]\n")

	steps := guideSteps(root)
	wantSubstrings(t, "guide (stale artifact)", steps, []string{
		"Commit review needs reviewer models before it will run under the compiled roster (" + resolver.RosterArtifactRelPath + ")",
		"`.local/config/agent-model/commit-reviewer-sec-audit`",
		"refuses every dispatch while an ACTIVE seat bound to a selector has an empty one",
	})
	bannedSubstrings(t, "guide (stale artifact)", steps, []string{"SHIPPED DEFAULT active seats", "`commit-reviewer-a` through `commit-reviewer-d` are the"})

	convergeRoster(t, root)
	steps = guideSteps(root)
	wantSubstrings(t, "guide (converged)", steps, []string{
		"are the SHIPPED DEFAULT active seats of " + resolver.ShippedBaseRelPath,
	})
	bannedSubstrings(t, "guide (converged)", steps, []string{"under the compiled roster", "agent-model/commit-reviewer-sec-audit"})
}

// ── second fix pass: membership before coverage, the recorded selector
//    path, loader-level refusals through guide ─────────────────────────────

// membershipInvalidRoot returns a converged install whose compiled artifact
// was hand-edited into the membership disagreement the reference loader
// raises on (validate_roster: "compiled review roster is inconsistent"): the
// active `free` tier still lists seat a while roster.seats marks it off.
// With selectors set, every active seat's selector holds a model id first.
func membershipInvalidRoot(t *testing.T, caps string, selectors bool) string {
	t.Helper()
	root := t.TempDir()
	isolateUserRoster(t)
	adoptRoster(t, root, caps, "")
	convergeRoster(t, root)
	if selectors {
		for _, id := range []string{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d"} {
			seedSelector(t, root, id, "some-model")
		}
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("update after seeding the selectors: %v\n%s", err, out)
		}
		convergeRoster(t, root)
	}
	editRosterArtifact(t, root, func(doc map[string]any) {
		seatDoc(doc, "commit-reviewer-a")["active"] = false
	})
	return root
}

// Root cause 2: `guide` never checked membership consistency. An active tier
// that lists an inactive seat parses fine, and before the check the compiled
// step reported the seat as inheriting the session model (or every seat as
// covered) while the loader refuses the whole review. The membership rule
// now runs before any coverage or inheritance is derived: the cannot-run
// step names the offending leaf with its tier, and nothing inherits.
func TestGuideRoster_InconsistentMembershipIsACannotRunStep(t *testing.T) {
	for name, tc := range map[string]struct {
		caps      string
		selectors bool
	}{
		"fallback selected, selectors empty":               {fallbackCapLine, false},
		"fallback selected, every selector configured":     {fallbackCapLine, true},
		"fallback not selected, every selector configured": {"", true},
	} {
		t.Run(name, func(t *testing.T) {
			root := membershipInvalidRoot(t, tc.caps, tc.selectors)
			const stepText = "Commit review cannot run under the compiled roster: " + resolver.RosterArtifactRelPath +
				" is inconsistent — its active tiers and roster.seats disagree, so the review consumers refuse to dispatch it " +
				"(active-tier leaves that are not active registered seats: commit-reviewer-a (tier free); active seats listed in no active tier: none) " +
				"— run `vh-agent-harness update` to rewrite it, then restart opencode"
			step, needed := reviewerModelStep(root)
			if !needed {
				t.Fatalf("an inconsistent artifact must produce a step")
			}
			wantSubstrings(t, "guide step", step, []string{stepText})
			bannedSubstrings(t, "guide step", step, []string{"inherit", "covered", "agent-model/"})
			steps := guideSteps(root)
			wantSubstrings(t, "guide", steps, []string{stepText})
			bannedSubstrings(t, "guide", steps, []string{"inherit", "covered"})
			var buf bytes.Buffer
			printNextStepsFooter(&buf, root)
			wantSubstrings(t, "footer", buf.String(), []string{stepText})
			bannedSubstrings(t, "footer", buf.String(), []string{"inherit", "covered"})
		})
	}
}

// The other side of the membership rule: an ACTIVE seat listed in no active
// tier is named with the tier the artifact records for it.
func TestGuideRoster_ActiveSeatOutsideEveryActiveTierIsACannotRunStep(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	adoptRoster(t, root, fallbackCapLine, "")
	convergeRoster(t, root)
	editRosterArtifact(t, root, func(doc map[string]any) {
		tierDoc(doc, "free")["leaves"] = []any{"commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d"}
	})
	step, needed := reviewerModelStep(root)
	if !needed {
		t.Fatalf("an inconsistent artifact must produce a step")
	}
	wantSubstrings(t, "guide step", step, []string{
		"active-tier leaves that are not active registered seats: none; active seats listed in no active tier: commit-reviewer-a (tier free)",
	})
	bannedSubstrings(t, "guide step", step, []string{"inherit", "covered", "agent-model/"})
}

// B1/B2 through guide: a loader-level refusal — a boolean written as null,
// an unsupported aggregation — is a cannot-run step. Before the fix the
// reader accepted these documents and the step said the seats inherit.
func TestGuideRoster_LoaderLevelRefusalIsACannotRunStep(t *testing.T) {
	cases := []struct {
		name string
		edit func(doc map[string]any)
		want string
	}{
		{"active written as null", func(doc map[string]any) {
			seatDoc(doc, "commit-reviewer-a")["active"] = nil
		}, `seat "commit-reviewer-a" field 'active' must be a boolean (it is null)`},
		{"session_model_fallback written as null", func(doc map[string]any) {
			doc["roster"].(map[string]any)["session_model_fallback"] = nil
		}, "roster.session_model_fallback must be a boolean (it is null)"},
		{"unsupported within_tier_aggregation", func(doc map[string]any) {
			tierDoc(doc, "free")["within_tier_aggregation"] = "hand-edited"
		}, `unsupported within_tier_aggregation "hand-edited" in tiers[0]; supported: [strict_consensus]`},
		{"disabled written as a string", func(doc map[string]any) {
			tierDoc(doc, "free")["disabled"] = "no"
		}, "tiers[0].disabled must be a boolean (it is a string)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			isolateUserRoster(t)
			adoptRoster(t, root, fallbackCapLine, "")
			convergeRoster(t, root)
			editRosterArtifact(t, root, tc.edit)
			step, needed := reviewerModelStep(root)
			if !needed {
				t.Fatalf("a refused artifact must produce a step")
			}
			wantSubstrings(t, "guide step", step, []string{
				"Commit review cannot run under the compiled roster: " + resolver.RosterArtifactRelPath +
					" on disk is not a readable compiled roster (review roster: the compiled artifact violates the consumer contract the reference loader enforces — " +
					tc.want + "; the review consumers refuse to dispatch it — re-run `vh-agent-harness update`) — run `vh-agent-harness update` to rewrite it, then restart opencode",
			})
			bannedSubstrings(t, "guide step", step, []string{
				"inherit the session model", "no selector is needed", "SHIPPED DEFAULT", "Commit review needs reviewer models",
			})
		})
	}
}

// S3: the selector the compiled step checks for a seat is the one the
// artifact records (`model.path` — the file `preflight_models` opens and
// opencode.jsonc references), not the legacy default path. A non-empty
// default selector must not read as coverage when the recorded path is
// empty, and the step names the recorded path.
func TestGuideRoster_SelectorCheckFollowsTheRecordedModelPath(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	adoptRoster(t, root, "", "")
	convergeRoster(t, root)
	for _, id := range []string{"commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d"} {
		seedSelector(t, root, id, "some-model")
	}
	if out, err := seamUpdateOut(t, root); err != nil {
		t.Fatalf("update after seeding the selectors: %v\n%s", err, out)
	}
	convergeRoster(t, root)
	const recorded = ".local/config/agent-model/custom/commit-reviewer-a"
	editRosterArtifact(t, root, func(doc map[string]any) {
		seatDoc(doc, "commit-reviewer-a")["model"] = map[string]any{"binding": "selector", "path": recorded}
	})
	// Control: seat a's DEFAULT selector holds a model id; the recorded one
	// does not exist.
	seedSelector(t, root, "commit-reviewer-a", "some-model")
	step, needed := reviewerModelStep(root)
	if !needed {
		t.Fatalf("the recorded selector is empty, so the seat is refused and a step is needed")
	}
	wantSubstrings(t, "guide step", step, []string{"`" + recorded + "`"})
	bannedSubstrings(t, "guide step", step, []string{"`.local/config/agent-model/commit-reviewer-a`", "agent-model/commit-reviewer-b"})

	// The recorded path holds a model id: covered, no step.
	p := filepath.Join(root, filepath.FromSlash(recorded))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("some-model\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if step, needed = reviewerModelStep(root); needed {
		t.Errorf("the recorded selector holds a model id, so no step is needed; got %q", step)
	}
}

// ── third pre-commit review: typed versus raw interpretation, the file the
//    loader cannot decode, class-aware steps, the mixed fixture, one line ──

// The reader used to RETURN a typed decode of a document it had validated by
// exact key, and `guide` gated the membership check on the typed flag: an
// aliased key let encoding/json read an inactive seat as active, and the
// cannot-run step was swapped for a coverage step. The typed artifact now
// derives from the validated representation, so every alias shape gets the
// step the exact keys warrant.
func TestGuideRoster_AnAliasedKeyNeverOverridesTheExactOne(t *testing.T) {
	const rel = resolver.RosterArtifactRelPath
	t.Run("an aliased active flag on a tier-listed seat", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		adoptRoster(t, root, fallbackCapLine, "")
		convergeRoster(t, root)
		editRosterArtifact(t, root, func(doc map[string]any) { seatDoc(doc, "commit-reviewer-d")["active"] = false })
		aliasRosterArtifactKey(t, root, `"active": false`, `"Active": true`)

		step, needed := reviewerModelStep(root)
		if !needed {
			t.Fatalf("an inconsistent artifact must produce a step")
		}
		wantSubstrings(t, "guide step", step, []string{
			"Commit review cannot run under the compiled roster: " + rel + " is inconsistent — its active tiers and roster.seats disagree, so the review consumers refuse to dispatch it " +
				"(active-tier leaves that are not active registered seats: commit-reviewer-d (tier free); active seats listed in no active tier: none)",
		})
		bannedSubstrings(t, "guide step", step, []string{"inherit", "SHIPPED DEFAULT", "Commit review needs reviewer models"})
	})
	t.Run("an aliased compiled flag on a consistent roster", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		adoptRoster(t, root, fallbackCapLine, "")
		convergeRoster(t, root)
		aliasRosterArtifactKey(t, root, `"compiled": true`, `"Compiled": false`)

		step, needed := reviewerModelStep(root)
		if !needed || !strings.Contains(step, "Reviewer seat(s) commit-reviewer-a, commit-reviewer-b, commit-reviewer-c, commit-reviewer-d bind no model in the compiled roster and inherit the session model") {
			t.Errorf("the exact key says compiled: the fallback step must follow, not the legacy one; step %q needed=%v", step, needed)
		}
		bannedSubstrings(t, "guide step", step, []string{"SHIPPED DEFAULT", "Commit review cannot run"})
	})
	t.Run("an aliased compiled flag on an inconsistent roster", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		adoptRoster(t, root, fallbackCapLine, "")
		convergeRoster(t, root)
		editRosterArtifact(t, root, func(doc map[string]any) { seatDoc(doc, "commit-reviewer-e")["active"] = true })
		aliasRosterArtifactKey(t, root, `"compiled": true`, `"Compiled": false`)

		step, needed := reviewerModelStep(root)
		if !needed || !strings.Contains(step, "active seats listed in no active tier: commit-reviewer-e (tier premium)") {
			t.Errorf("the exact key says compiled: the membership rule must run and name seat e; step %q needed=%v", step, needed)
		}
		bannedSubstrings(t, "guide step", step, []string{"inherit", "SHIPPED DEFAULT"})
	})
}

// S1: the loader opens the file as UTF-8 text and raises on an invalid byte
// sequence. encoding/json would substitute U+FFFD and accept the document,
// so the step for it is the cannot-run step, never a coverage step.
func TestGuideRoster_AnInvalidUTF8ByteSequenceIsACannotRunStep(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	adoptRoster(t, root, fallbackCapLine, "")
	convergeRoster(t, root)
	raw := readRosterBytes(t, root)
	edited := bytes.Replace(raw, []byte(`"by": "`), []byte("\"by\": \"\xff"), 1)
	if bytes.Equal(raw, edited) {
		t.Fatalf("fixture guard: the artifact carries generated.by")
	}
	if err := os.WriteFile(rosterArtifactPath(root), edited, 0o644); err != nil {
		t.Fatal(err)
	}
	step, needed := reviewerModelStep(root)
	if !needed {
		t.Fatalf("a document the loader cannot decode must produce a step")
	}
	wantSubstrings(t, "guide step", step, []string{
		"Commit review cannot run under the compiled roster: " + resolver.RosterArtifactRelPath + " on disk is not a readable compiled roster",
		"not valid JSON: it holds a byte sequence that is not UTF-8",
		"— the review consumers refuse to dispatch on it; run `vh-agent-harness update` to rewrite it, then restart opencode",
	})
	bannedSubstrings(t, "guide step", step, []string{"inherit the session model", "SHIPPED DEFAULT", "Commit review needs reviewer models"})
}

// S2(c): for the refusal classes the reference loader ACCEPTS (Known limits
// in this release), a live review keeps dispatching the roster. The step
// says the loader keeps dispatching it while `guide` cannot classify it —
// never "Commit review cannot run under the compiled roster", which is the
// wording for a document the loader refuses too.
func TestGuideRoster_ReaderOnlyRefusalSaysTheLoaderKeepsDispatching(t *testing.T) {
	const rel = resolver.RosterArtifactRelPath
	cases := []struct {
		name string
		edit func(doc map[string]any)
		want string
	}{
		{"roster section at another schema version", func(doc map[string]any) {
			doc["roster"].(map[string]any)["schema_version"] = 2
		}, "review roster: the compiled artifact carries roster.schema_version 2 but this binary reads version 1"},
		{"tier name that is not a string", func(doc map[string]any) {
			tierDoc(doc, "free")["name"] = 7
		}, "the compiled artifact carries a value this reader cannot represent"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			isolateUserRoster(t)
			adoptRoster(t, root, fallbackCapLine, "")
			convergeRoster(t, root)
			editRosterArtifact(t, root, tc.edit)

			step, needed := reviewerModelStep(root)
			if !needed {
				t.Fatalf("a roster guide cannot classify must produce a step")
			}
			wantSubstrings(t, "guide step", step, []string{
				"Commit review keeps dispatching the compiled roster on disk, but this guide cannot classify it: " + rel +
					" on disk is a compiled roster the reference loader accepts and keeps dispatching, but `guide` refuses to classify it (" + tc.want,
				"this guide cannot say which active seats still need a model; run `vh-agent-harness update` to rewrite it, then restart opencode",
			})
			bannedSubstrings(t, "guide step", step, []string{
				"Commit review cannot run", "refuse to dispatch", "inherit the session model", "SHIPPED DEFAULT", "Commit review needs reviewer models",
			})
			steps := guideSteps(root)
			if !strings.Contains(steps, step) {
				t.Errorf("the installed-phase guide must carry the step; steps:\n%s", steps)
			}
		})
	}
}

// An uncompiled document at a roster section version this binary does not
// read is skipped by the loader like any other uncompiled one: a live review
// dispatches the LEGACY two-file roster, and the legacy step follows under a
// NOTE — never a cannot-run step for a compiled roster.
func TestGuideRoster_AnUnknownUncompiledDocumentTakesTheLegacyPathUnderANote(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	adoptRoster(t, root, fallbackCapLine, "")
	convergeRoster(t, root)
	placeholder := []byte(`{"schema_version": 2, "roster": {"schema_version": 2, "compiled": false}}` + "\n")
	if err := os.WriteFile(rosterArtifactPath(root), placeholder, 0o644); err != nil {
		t.Fatal(err)
	}
	step, needed := reviewerModelStep(root)
	if !needed {
		t.Fatalf("the legacy seats are unconfigured, so a step is needed")
	}
	note := "NOTE: " + resolver.RosterArtifactRelPath + " on disk is not a compiled roster this binary reads (review roster: the artifact on disk carries roster.schema_version 2 but this binary reads version 1"
	wantSubstrings(t, "guide step", step, []string{
		note,
		"so the review consumers skip it and a live review dispatches the LEGACY two-file roster; run `vh-agent-harness update` to rewrite it, then restart opencode. ",
		"are the SHIPPED DEFAULT active seats of " + resolver.ShippedBaseRelPath,
	})
	bannedSubstrings(t, "guide step", step, []string{"Commit review cannot run under the compiled roster", "inherit the session model", "unapplied"})
}

// S4: one mixed roster — the fallback selected, one seat bound to a selector
// whose file is empty, the other active seats unresolved — must carry BOTH
// halves of the compiled step: the refused seat with its selector file, and
// the trailing note naming the seats that inherit the session model.
func TestGuideRoster_AMixedRosterListsTheRefusedSeatsAndTheInheritingOnes(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	adoptRoster(t, root, fallbackCapLine, "")
	seedSelector(t, root, "commit-reviewer-a", "some-model")
	if out, err := seamUpdateOut(t, root); err != nil {
		t.Fatalf("update after seeding the selector: %v\n%s", err, out)
	}
	convergeRoster(t, root)
	// The operator emptied the selector again without re-running `update`:
	// the artifact still binds seat a to that file.
	seedEmptySelector(t, root, "commit-reviewer-a")

	step, needed := reviewerModelStep(root)
	if !needed {
		t.Fatalf("a selector-bound seat with an empty selector needs a step")
	}
	const inheritanceNote = " Seat(s) commit-reviewer-b, commit-reviewer-c, commit-reviewer-d bind no model in the compiled roster and inherit the session model; they need no selector."
	wantSubstrings(t, "guide step", step, []string{
		"Commit review needs reviewer models before it will run under the compiled roster (" + resolver.RosterArtifactRelPath + "): ",
		"write a model id into the selector file of every named seat — `.local/config/agent-model/commit-reviewer-a` — ",
		"while an ACTIVE seat bound to a selector has an empty one",
		inheritanceNote,
	})
	// The refusal list comes first; the inheritance note trails the step.
	if !strings.HasSuffix(step, inheritanceNote) {
		t.Errorf("the inheritance note must trail the step; step %q", step)
	}
	bannedSubstrings(t, "guide step", step, []string{
		"agent-model/commit-reviewer-b", "agent-model/commit-reviewer-c", "agent-model/commit-reviewer-d",
		"Reviewer seat(s) commit-reviewer-a", "Commit review cannot run",
	})
	var buf bytes.Buffer
	printNextStepsFooter(&buf, root)
	wantSubstrings(t, "footer", buf.String(), []string{"`.local/config/agent-model/commit-reviewer-a`", inheritanceNote})
}

// S5: the cannot-run step for an inconsistent roster is folded onto one
// line. A tier name carried in the file must not be able to forge a line of
// the step list.
func TestGuideRoster_InconsistentStepStaysOnOneLine(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	adoptRoster(t, root, fallbackCapLine, "")
	convergeRoster(t, root)
	editRosterArtifact(t, root, func(doc map[string]any) {
		tierDoc(doc, "free")["name"] = "fr\nee\r\nforged PASS x"
		seatDoc(doc, "commit-reviewer-a")["active"] = false
	})
	step, needed := reviewerModelStep(root)
	if !needed {
		t.Fatalf("an inconsistent artifact must produce a step")
	}
	if strings.ContainsAny(step, "\r\n") {
		t.Errorf("the step must stay on one line: %q", step)
	}
	wantSubstrings(t, "guide step", step, []string{"commit-reviewer-a (tier fr ee forged PASS x)"})
}

// TestLegacyRoster_ParityWithTheReferenceLoader drives the two-file roster
// derivation (loadLegacyRoster — guide and config-refs) AND the reference
// loader's own load path (tier_cascade.py CascadeConfig.from_file with the
// shipped base and an override, then validate_roster) over the same files:
// every override the loader raises on must be unloadable in Go, and every
// override the loader dispatches must yield the same active seats. The
// loader and the base are rendered from the embedded corpus into a scratch
// directory — nothing is written under templates/core/. The loader run is
// skipped — explicitly — when python3 is not on PATH.
func TestLegacyRoster_ParityWithTheReferenceLoader(t *testing.T) {
	type row struct {
		name string
		// override is the legacy override body; "" = none, "dir" = a
		// directory at the override path, "recipe" = the shipped minimal
		// 2+1 recipe.
		override   string
		refused    bool
		wantActive string
	}
	const aToD = "commit-reviewer-a,commit-reviewer-b,commit-reviewer-c,commit-reviewer-d"
	rows := []row{
		{name: "no override", override: "", wantActive: aToD},
		{name: "the shipped minimal 2+1 recipe", override: "recipe", wantActive: "commit-reviewer-a,commit-reviewer-b,commit-reviewer-c"},
		{name: "all five seats active (the capacity bound, not over it)", override: `{"tiers":[{"name":"all","leaves":["commit-reviewer-a","commit-reviewer-b","commit-reviewer-c","commit-reviewer-d","commit-reviewer-e"]}]}` + "\n", wantActive: aToD + ",commit-reviewer-e"},
		{name: "a directory at the override path is not consulted", override: "dir", wantActive: aToD},
		{name: "override that is not JSON", override: "{not json", refused: true},
		{name: "override that is not an object", override: "[]\n", refused: true},
		{name: "override with a JSONC comment", override: "{\n  // tiers\n  \"tiers\": [{\"name\": \"solo\", \"leaves\": [\"commit-reviewer-b\"]}]\n}\n", refused: true},
		{name: "unsupported within_tier_aggregation", override: `{"tiers":[{"name":"free","leaves":["commit-reviewer-b","commit-reviewer-c"],"within_tier_aggregation":"hand-edited"}]}` + "\n", refused: true},
		{name: "unknown leaf", override: `{"tiers":[{"name":"free","leaves":["commit-reviewer-b","commit-reviewer-x"]}]}` + "\n", refused: true},
		{name: "no active tier", override: `{"tiers":[]}` + "\n", refused: true},
		{name: "one generalist", override: `{"tiers":[{"name":"free","leaves":["commit-reviewer-a","commit-reviewer-b"]}]}` + "\n", refused: true},
		{name: "no generalist", override: `{"tiers":[{"name":"free","leaves":["commit-reviewer-a"]}]}` + "\n", refused: true},
		{name: "a leaf on two tiers", override: `{"tiers":[{"name":"x","leaves":["commit-reviewer-b","commit-reviewer-c"]},{"name":"y","leaves":["commit-reviewer-b","commit-reviewer-d"]}]}` + "\n", refused: true},
		{name: "disabled written as a string", override: `{"tiers":[{"name":"free","leaves":["commit-reviewer-b","commit-reviewer-c"],"disabled":"no"}]}` + "\n", refused: true},
		{name: "a tier with no leaves key", override: `{"tiers":[{"name":"free"}]}` + "\n", refused: true},
		{name: "a leaf_roles entry with a null lens (a half entry)", override: `{"panel":{"leaf_roles":{"commit-reviewer-b":{"role":"r1_redundant","lens":null}}}}` + "\n", refused: true},
		{name: "a leaf_roles entry naming an undefined role", override: `{"panel":{"leaf_roles":{"commit-reviewer-b":{"role":"r9_nowhere","lens":"block_finder"}}}}` + "\n", refused: true},
		{name: "a leaf_roles entry that is not an object", override: `{"panel":{"leaf_roles":{"commit-reviewer-b":"generalist"}}}` + "\n", refused: true},
		{name: "lightweight_review replaced by a list", override: `{"lightweight_review":[]}` + "\n", refused: true},
		{name: "lightweight_review.doc_globs replaced by a string", override: `{"lightweight_review":{"doc_globs":"docs/**"}}` + "\n", refused: true},
		{name: "schema_version 3", override: `{"schema_version":3}` + "\n", refused: true},
		{name: "escalation_policy the loader does not support", override: `{"escalation_policy":"first_approve"}` + "\n", refused: true},
		{name: "fail_fast replaced by a string", override: `{"fail_fast":"no"}` + "\n", refused: true},
		// The loader opens the override as UTF-8 text: an invalid byte
		// sequence raises there (encoding/json would accept it with U+FFFD).
		{name: "override with an invalid UTF-8 byte sequence", override: "{\"tiers\":[{\"name\":\"free\",\"leaves\":[\"commit-reviewer-b\",\"commit-reviewer-c\"],\"description\":\"\xff\"}]}\n", refused: true},
	}
	// One scratch directory for every case: t.TempDir() inside a subtest is
	// removed when the subtest ends, before the loader runs.
	scratch := t.TempDir()
	baseBody, err := corpus.CoreFS.ReadFile(corpus.CoreDir + "/" + resolver.ShippedBaseRelPath)
	if err != nil {
		t.Fatalf("read the embedded shipped base: %v", err)
	}
	type result struct {
		r          row
		root       string
		active     string
		gotRefused bool
		overridden bool
	}
	results := make([]result, 0, len(rows))
	for i, r := range rows {
		t.Run(fmt.Sprintf("%02d-%s", i, r.name), func(t *testing.T) {
			root := filepath.Join(scratch, fmt.Sprintf("case-%02d", i))
			base := filepath.Join(root, filepath.FromSlash(resolver.ShippedBaseRelPath))
			if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(base, baseBody, 0o644); err != nil {
				t.Fatal(err)
			}
			overridePath := filepath.Join(root, filepath.FromSlash(resolver.LegacyOverrideRelPath))
			switch r.override {
			case "dir":
				if err := os.MkdirAll(overridePath, 0o755); err != nil {
					t.Fatal(err)
				}
			case "recipe":
				writeShippedMinimalRecipe(t, root)
			case "":
			default:
				if err := os.MkdirAll(filepath.Dir(overridePath), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(overridePath, []byte(r.override), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			st := loadLegacyRoster(root)
			// Recorded before any assertion: a failing Go-side row must
			// still reach the loader, so the report names both verdicts.
			results = append(results, result{r: r, root: root, active: strings.Join(st.active, ","), gotRefused: !st.loadable(), overridden: st.overridden})
			if st.loadable() == r.refused {
				t.Fatalf("loadLegacyRoster refused=%v, want %v (state %+v)", !st.loadable(), r.refused, st)
			}
			if !r.refused {
				if st.active == nil || strings.Join(st.active, ",") != r.wantActive {
					t.Errorf("active seats = %q, want %q", strings.Join(st.active, ","), r.wantActive)
				}
				if want := r.override != "" && r.override != "dir"; st.overridden != want {
					t.Errorf("overridden = %v, want %v", st.overridden, want)
				}
			}
		})
	}
	if len(results) != len(rows) {
		t.Fatalf("every parity row must be recorded: %d of %d", len(results), len(rows))
	}

	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not on PATH — the reference loader cannot be driven from Go (tier_cascade_test.go pins the loader on its own); the Go-side assertions above ran")
	}
	scripts := filepath.Join(scratch, "loader", ".opencode", "sys-scripts")
	loaderBody, err := corpus.CoreFS.ReadFile(corpus.CoreDir + "/.opencode/sys-scripts/tier_cascade.py")
	if err != nil {
		t.Fatalf("read the embedded loader: %v", err)
	}
	if err := os.MkdirAll(scripts, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scripts, "tier_cascade.py"), loaderBody, 0o644); err != nil {
		t.Fatal(err)
	}
	// One Python process over every case: the loader's own legacy load
	// path, which is what a review runs before a dispatch when no compiled
	// roster is active. -B keeps Python from writing a __pycache__.
	const prog = `import json, sys
sys.path.insert(0, sys.argv[1])
import tier_cascade as tc
out = []
for spec in sys.argv[2:]:
    base, ov = spec.split("::")
    try:
        cfg = tc.CascadeConfig.from_file(base, override_path=None if ov == "NONE" else ov)
        tc.validate_roster(cfg)
        out.append({"ok": True, "active": tc.active_leaves(cfg)})
    except Exception as exc:
        out.append({"ok": False, "error": type(exc).__name__ + ": " + str(exc)})
print(json.dumps(out))
`
	args := []string{"-B", "-c", prog, scripts}
	for _, res := range results {
		ov := "NONE"
		if res.r.override != "" {
			ov = filepath.Join(res.root, filepath.FromSlash(resolver.LegacyOverrideRelPath))
		}
		args = append(args, filepath.Join(res.root, filepath.FromSlash(resolver.ShippedBaseRelPath))+"::"+ov)
	}
	outBytes, err := exec.Command(python, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("reference loader run failed: %v\n%s", err, outBytes)
	}
	var verdicts []struct {
		OK     bool     `json:"ok"`
		Active []string `json:"active"`
		Error  string   `json:"error"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(outBytes), &verdicts); err != nil {
		t.Fatalf("the reference loader printed no verdict list: %v\n%s", err, outBytes)
	}
	if len(verdicts) != len(results) {
		t.Fatalf("the reference loader answered %d of %d cases", len(verdicts), len(results))
	}
	var nRefused, nAccepted int
	for i, res := range results {
		v := verdicts[i]
		switch {
		case res.r.refused:
			nRefused++
			if v.OK {
				t.Errorf("%s: the reference loader ACCEPTS this override; the Go refusal is not the loader's — remove it from the mirrored set or re-derive the rule", res.r.name)
			}
		default:
			nAccepted++
			if !v.OK {
				t.Errorf("%s: the reference loader refuses an override loadLegacyRoster accepts: %s", res.r.name, v.Error)
				continue
			}
			if got := strings.Join(v.Active, ","); got != res.active {
				t.Errorf("%s: active seats differ — loader %q, Go %q", res.r.name, got, res.active)
			}
		}
	}
	t.Logf("legacy roster parity with the reference loader: %d refused overrides, %d accepted controls", nRefused, nAccepted)
}

// ── fourth fix pass: the stale-path advice follows what `update` really
//    does; a reader-only refusal beside a membership defect; one-line paths ──

// The gate's finding (tier1_c-F1) through `guide`: under a DESELECTED
// compiler `update` resets only a well-formed compiled artifact. For an
// unparseable document, an unreadable file or a non-regular entry the step
// — and the install/update footer that shares it — sends the operator to
// remove or repair the exact path by hand first and says `update` does not
// touch it: never "run `update` to rewrite it", which would leave the file
// exactly as it is.
func TestGuideRoster_StalePathNeverPrescribesAnUpdateThatLeavesTheFile(t *testing.T) {
	const rel = resolver.RosterArtifactRelPath
	const untouched = "`vh-agent-harness update` does not touch it — "
	const byHand = " by hand, then run `vh-agent-harness update`, then restart opencode"
	cases := []struct {
		name  string
		plant func(t *testing.T, root string)
		want  []string
	}{
		{"an unparseable document", func(t *testing.T, root string) {
			if err := os.WriteFile(rosterArtifactPath(root), []byte("{not json"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, []string{
			"Commit review cannot run under the compiled roster: " + rel + " on disk is not a readable compiled roster (review roster: the compiled artifact is not valid JSON: invalid character 'n' looking for beginning of object key string) — the review consumers refuse to dispatch on it; " + untouched + "remove or repair " + rel + byHand + " — `{file:}` model bindings are resolved at config load.",
		}},
		{"a directory at the path", func(t *testing.T, root string) { replaceArtifactWithDirectory(t, root) }, []string{
			"NOTE: " + rel + " is not a regular file (a directory), so the review consumers skip it and a live review dispatches the LEGACY two-file roster; " + untouched + "remove " + rel + byHand + ".",
		}},
		{"an unreadable file", func(t *testing.T, root string) {
			if os.Geteuid() == 0 {
				t.Skip("permission bits do not restrict root; the directory case covers the non-ENOENT read error")
			}
			p := rosterArtifactPath(root)
			if err := os.Chmod(p, 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(p, 0o644) })
		}, []string{
			"Commit review cannot run under the compiled roster: " + rel + " on disk is not a readable compiled roster (open ",
			": permission denied) — the review consumers refuse to dispatch on it; " + untouched + "restore its readability or remove " + rel + byHand + " — `{file:}` model bindings are resolved at config load.",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := staleRosterRoot(t)
			tc.plant(t, root)

			steps := guideSteps(root)
			wantSubstrings(t, "guide", steps, tc.want)
			bannedSubstrings(t, "guide", steps, []string{"update` to rewrite", "update` replaces", "under the compiled roster (" + rel + "): write a model id"})
			var buf bytes.Buffer
			printNextStepsFooter(&buf, root)
			wantSubstrings(t, "footer", buf.String(), tc.want)
			bannedSubstrings(t, "footer", buf.String(), []string{"update` to rewrite", "update` replaces"})
		})
	}
}

// S3: a document that breaks a reader-only rule AND the membership rule is
// one the reference loader RAISES on, so the step is the cannot-run step and
// names both rules — never "commit review keeps dispatching the compiled
// roster", which describes a document the loader accepts.
func TestGuideRoster_ReaderOnlyRefusalBesideAMembershipDefectIsACannotRunStep(t *testing.T) {
	const rel = resolver.RosterArtifactRelPath
	root := t.TempDir()
	isolateUserRoster(t)
	adoptRoster(t, root, fallbackCapLine, "")
	convergeRoster(t, root)
	editRosterArtifact(t, root, func(doc map[string]any) {
		doc["roster"].(map[string]any)["schema_version"] = 2
		seatDoc(doc, "commit-reviewer-a")["active"] = false
	})

	step, needed := reviewerModelStep(root)
	if !needed {
		t.Fatalf("a document the loader refuses must produce a step")
	}
	const stepText = "Commit review cannot run under the compiled roster: " + rel + " on disk is a compiled roster whose active tiers and roster.seats disagree, so the review consumers refuse to dispatch it, and which `guide` also refuses to classify " +
		"(review roster: the compiled artifact's active tiers and roster.seats disagree (active-tier leaves that are not active registered seats: commit-reviewer-a; active seats listed in no active tier: ), " +
		"so the reference loader refuses it before any dispatch and a live review cannot dispatch it; this reader also refuses it (roster.schema_version 2 where this binary reads version 1) — re-run `vh-agent-harness update`) " +
		"— run `vh-agent-harness update` to rewrite it, then restart opencode — `{file:}` model bindings are resolved at config load."
	wantSubstrings(t, "guide step", step, []string{stepText})
	bannedSubstrings(t, "guide step", step, []string{
		"keeps dispatching", "cannot say which active seats", "inherit", "covered", "SHIPPED DEFAULT", "Commit review needs reviewer models",
	})
	steps := guideSteps(root)
	wantSubstrings(t, "guide", steps, []string{stepText})
	bannedSubstrings(t, "guide", steps, []string{"keeps dispatching", "inherit", "covered"})
	var buf bytes.Buffer
	printNextStepsFooter(&buf, root)
	wantSubstrings(t, "footer", buf.String(), []string{stepText})
	bannedSubstrings(t, "footer", buf.String(), []string{"keeps dispatching", "inherit", "covered"})
}

// S1: the selector path the artifact records (`model.path`) is printed
// through rosterOneLine. A path carrying a line break must neither split the
// step nor forge a line of the step list.
func TestGuideRoster_ARecordedSelectorPathIsFoldedOntoOneLine(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	adoptRoster(t, root, "", "")
	convergeRoster(t, root)
	// Only seat a is refused: the others carry a model id.
	for _, id := range []string{"commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d"} {
		seedSelector(t, root, id, "some-model")
	}
	if out, err := seamUpdateOut(t, root); err != nil {
		t.Fatalf("update after seeding the selectors: %v\n%s", err, out)
	}
	convergeRoster(t, root)
	editRosterArtifact(t, root, func(doc map[string]any) {
		seatDoc(doc, "commit-reviewer-a")["model"] = map[string]any{"binding": "selector", "path": ".local/config/agent-model/custom/commit-reviewer-\na"}
	})

	step, needed := reviewerModelStep(root)
	if !needed {
		t.Fatalf("the recorded selector is empty, so the seat is refused and a step is needed")
	}
	if strings.ContainsAny(step, "\r\n") {
		t.Errorf("a recorded path carrying a line break must not split the step: %q", step)
	}
	// rosterOneLine folds the break to a space: the path stays one token of
	// the step, and the step stays one line.
	wantSubstrings(t, "guide step", step, []string{
		"write a model id into the selector file of every named seat — `.local/config/agent-model/custom/commit-reviewer- a` — ",
	})
	steps := guideSteps(root)
	if n := strings.Count(steps, "\n"); n != len(nextSteps(detectHarnessState(root)))-1 {
		t.Errorf("a forged line must not be able to enter the step list (%d line breaks for %d steps)", n, len(nextSteps(detectHarnessState(root))))
	}
}
