package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/vhqtvn/vh-agent-harness/internal/lineage"
	"github.com/vhqtvn/vh-agent-harness/internal/ownership"
	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
)

// These tests pin the uninstall side of the leaf-prompt retention contract: no
// command deletes the generated copy automatically. Uninstall enumerates the
// harness footprint by re-rendering the corpus, and with a declared seat that
// render stages the copy as platform_managed — the sweep would take it while a
// preserved OpenCode config still references it through a {file:} path, which
// fails OpenCode's whole config load. The rule that keeps it (see
// retainedGeneratedOutputs in uninstall.go) is a named exclusion from the
// sweep, not a comparison buried in the loop, and the note below is what
// uninstall prints when a copy was retained.
//
// Every row runs against an isolated temporary install; the uninstall verb is
// never aimed at this repository.

// retainedNotePrefix opens the retained-output note in an uninstall report.
const retainedNotePrefix = "note: uninstall retained "

// retainedNotes returns the retained-output notes in an uninstall report.
func retainedNotes(out string) []string {
	var notes []string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, retainedNotePrefix) {
			notes = append(notes, line)
		}
	}
	return notes
}

// assertManagedSweepRan pins that the sweep was not shortened by the rule: the
// seam-managed probe and the lineage record are gone.
func assertManagedSweepRan(t *testing.T, root string) {
	t.Helper()
	if pathExists(t, filepath.Join(root, filepath.FromSlash(seamManagedProbe))) {
		t.Errorf("managed %s still present after uninstall", seamManagedProbe)
	}
	if pathExists(t, lineage.FilePath(root)) {
		t.Errorf("lineage still present after uninstall (should be removed last)")
	}
}

// TestRetainedGeneratedOutputs_NamesLeafPromptOnly pins the rule itself: the
// generated leaf prompt is the one retained output, and the other generated
// roster output — the effective roster — deliberately is not. Nothing
// references the effective roster through a {file:} path in an OpenCode
// config (the orchestrator prompt names it in prose and the cascade loader
// reads it at run time), and uninstall removes both in the same sweep, so its
// removal cannot dangle a config load.
func TestRetainedGeneratedOutputs_NamesLeafPromptOnly(t *testing.T) {
	reason, ok := retainedGeneratedOutputs[resolver.LeafPromptRelPath]
	if !ok {
		t.Fatalf("the generated leaf prompt must be a retained generated output; rule names %v", retainedGeneratedOutputs)
	}
	for _, want := range []string{"{file:} path", "config load"} {
		if !strings.Contains(reason, want) {
			t.Errorf("the retention reason must say %q; got %q", want, reason)
		}
	}
	if _, ok := retainedGeneratedOutputs[resolver.RosterArtifactRelPath]; ok {
		t.Errorf("the effective roster must NOT be a retained output: nothing references it through a {file:} path in a config")
	}
	if len(retainedGeneratedOutputs) != 1 {
		t.Errorf("the rule must name exactly the leaf prompt; got %v", retainedGeneratedOutputs)
	}
	if !isRetainedGeneratedOutput(resolver.LeafPromptRelPath) {
		t.Errorf("the sweep guard must recognize the leaf prompt")
	}
	if isRetainedGeneratedOutput(".opencode/config/other.md") {
		t.Errorf("the sweep guard must not retain an unnamed path")
	}
}

// TestSeamUninstall_RetainsGeneratedLeafPrompt_WithDeclaredSeat is the defect
// row: a declared seat has the copy staged as platform_managed and referenced
// from opencode.jsonc. Uninstall must leave the copy byte-identical (sha256
// before and after), sweep everything else as before — managed files, the
// effective roster, the config with its declared blocks, the lineage — and
// print the note once, naming the copy and how to remove it by hand.
func TestSeamUninstall_RetainsGeneratedLeafPrompt_WithDeclaredSeat(t *testing.T) {
	root := activeLeafPromptRoot(t)

	// The precondition that makes the reference real: the declared block
	// points at the copy, and the compiled roster exists beside it.
	assertDeclaredSeatReferencesLeafPrompt(t, root)
	artifact := filepath.Join(root, filepath.FromSlash(resolver.RosterArtifactRelPath))
	if !pathExists(t, artifact) {
		t.Fatalf("precondition: the effective roster must exist with a declared seat")
	}
	before := fileSHA256Hex(t, leafPromptPath(root))

	out, err := uninstallOut(t, root, false)
	if err != nil {
		t.Fatalf("seam uninstall: %v\n%s", err, out)
	}

	if after := fileSHA256Hex(t, leafPromptPath(root)); after != before {
		t.Errorf("the generated leaf prompt must survive uninstall byte for byte; sha256 before %s, after %s", before, after)
	}
	assertManagedSweepRan(t, root)
	if pathExists(t, artifact) {
		t.Errorf("the effective roster must be removed as before: it is not a retained output")
	}
	if pathExists(t, filepath.Join(root, opencodeJSONCRel)) {
		t.Errorf("opencode.jsonc is platform_managed here and must be removed as before")
	}

	notes := retainedNotes(out)
	if len(notes) != 1 {
		t.Fatalf("uninstall must print exactly one retained-output note; got %d\n%s", len(notes), out)
	}
	note := notes[0]
	for _, want := range []string{
		resolver.LeafPromptRelPath,
		"{file:} path",
		"config load",
		"rm " + resolver.LeafPromptRelPath,
	} {
		if !strings.Contains(note, want) {
			t.Errorf("the retained-output note must say %q; got %q", want, note)
		}
	}
	if strings.Contains(note, opencodeJSONCRel) {
		t.Errorf("no config was preserved here, so the note must not claim one; got %q", note)
	}
}

// TestSeamUninstall_NoRetainedOutputNote_WhenNothingIsRetained is the
// never-opted-in row: a repo where the copy was never generated must see
// today's uninstall unchanged — no note, no mention of the path, nothing
// retained beyond the existing behavior. Both ways of never opting in are
// covered: the capability never selected, and selected with no declared seat.
func TestSeamUninstall_NoRetainedOutputNote_WhenNothingIsRetained(t *testing.T) {
	cases := []struct {
		name    string
		install func(t *testing.T, root string)
	}{
		{"capability never selected", seamInstallMinimalInto},
		{"capability selected, no declared seat", seamInstallInto},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			isolateUserRoster(t)
			tc.install(t, root)
			if pathExists(t, leafPromptPath(root)) {
				t.Fatalf("precondition: nothing may have generated the copy")
			}

			out, err := uninstallOut(t, root, false)
			if err != nil {
				t.Fatalf("seam uninstall: %v\n%s", err, out)
			}

			if notes := retainedNotes(out); len(notes) != 0 {
				t.Errorf("nothing is retained, so no retained-output note; got %v\n%s", notes, out)
			}
			if strings.Contains(out, resolver.LeafPromptRelPath) {
				t.Errorf("the report must not mention a copy that was never generated; got\n%s", out)
			}
			if pathExists(t, leafPromptPath(root)) {
				t.Errorf("uninstall must not leave a copy behind that it never found")
			}
			assertManagedSweepRan(t, root)
		})
	}
}

// TestSeamUninstall_RetainsDormantLeafPrompt is the dormant row: once the
// roster goes dormant the copy is no longer staged, so the sweep never saw it
// — today's uninstall already left it on disk, silently. The retention must
// hold the same for every way a render goes dormant, and the note must now
// say so: the copy is byte-identical and named once.
func TestSeamUninstall_RetainsDormantLeafPrompt(t *testing.T) {
	for _, route := range dormantLeafPromptRoutes {
		t.Run(route.name, func(t *testing.T) {
			root := activeLeafPromptRoot(t)
			route.goDormant(t, root)
			quietDormantUpdate(t, root)
			before := fileSHA256Hex(t, leafPromptPath(root))

			out, err := uninstallOut(t, root, false)
			if err != nil {
				t.Fatalf("seam uninstall: %v\n%s", err, out)
			}

			if after := fileSHA256Hex(t, leafPromptPath(root)); after != before {
				t.Errorf("the dormant copy must survive uninstall byte for byte; sha256 before %s, after %s", before, after)
			}
			notes := retainedNotes(out)
			if len(notes) != 1 || !strings.Contains(notes[0], resolver.LeafPromptRelPath) {
				t.Errorf("uninstall must print one note naming the dormant copy; got %v\n%s", notes, out)
			}
			assertManagedSweepRan(t, root)
		})
	}
}

// TestSeamUninstall_RetainedLeafPromptKeepsPreservedConfigLoadable is the
// sharp form of the defect: opencode.jsonc carrying the declared block is
// raised to project_owned, so uninstall preserves it — with its {file:}
// reference to the copy. The retained copy is then exactly what keeps the
// config loadable. The config and the copy are both byte-identical, the
// reference is still there, and the note says a config is still on disk and
// may be the one referencing the copy.
func TestSeamUninstall_RetainedLeafPromptKeepsPreservedConfigLoadable(t *testing.T) {
	root := activeLeafPromptRoot(t)

	// Raise the config AFTER the declared block was rendered into it, so the
	// preserved file is one that references the copy.
	writeOwnershipOverrides(t, root, map[string]string{opencodeJSONCRel: string(ownership.ClassProjectOwned)})
	if out, err := seamUpdateOut(t, root); err != nil {
		t.Fatalf("update with the config raised: %v\n%s", err, out)
	}
	assertDeclaredSeatReferencesLeafPrompt(t, root)
	configPath := filepath.Join(root, opencodeJSONCRel)
	configBefore := fileSHA256Hex(t, configPath)
	promptBefore := fileSHA256Hex(t, leafPromptPath(root))

	out, err := uninstallOut(t, root, false)
	if err != nil {
		t.Fatalf("seam uninstall: %v\n%s", err, out)
	}

	if after := fileSHA256Hex(t, configPath); after != configBefore {
		t.Errorf("the project-owned config must be preserved byte for byte; sha256 before %s, after %s", configBefore, after)
	}
	assertDeclaredSeatReferencesLeafPrompt(t, root)
	if after := fileSHA256Hex(t, leafPromptPath(root)); after != promptBefore {
		t.Errorf("the referenced copy must survive uninstall byte for byte; sha256 before %s, after %s", promptBefore, after)
	}
	if !strings.Contains(out, opencodeJSONCRel+"  (project-owned)") {
		t.Errorf("the leftover report must list the preserved config; got\n%s", out)
	}

	notes := retainedNotes(out)
	if len(notes) != 1 {
		t.Fatalf("uninstall must print exactly one retained-output note; got %d\n%s", len(notes), out)
	}
	for _, want := range []string{resolver.LeafPromptRelPath, opencodeJSONCRel + " is still on disk and may be the config referencing it."} {
		if !strings.Contains(notes[0], want) {
			t.Errorf("the retained-output note must say %q; got %q", want, notes[0])
		}
	}
	assertManagedSweepRan(t, root)
}

// TestSeamUninstall_ForceStillRetainsLeafPrompt pins that the rule sits above
// --force: project-owned files go as before, the copy stays byte-identical,
// and the note prints — without the preserved-config sentence, because --force
// took opencode.jsonc too.
func TestSeamUninstall_ForceStillRetainsLeafPrompt(t *testing.T) {
	root := activeLeafPromptRoot(t)
	before := fileSHA256Hex(t, leafPromptPath(root))

	out, err := uninstallOut(t, root, true)
	if err != nil {
		t.Fatalf("seam uninstall --force: %v\n%s", err, out)
	}

	if after := fileSHA256Hex(t, leafPromptPath(root)); after != before {
		t.Errorf("--force must still retain the copy byte for byte; sha256 before %s, after %s", before, after)
	}
	if pathExists(t, filepath.Join(root, ".gitignore")) {
		t.Errorf("--force must still remove project-owned files (.gitignore)")
	}
	if pathExists(t, filepath.Join(root, opencodeJSONCRel)) {
		t.Errorf("--force must still remove opencode.jsonc")
	}
	notes := retainedNotes(out)
	if len(notes) != 1 {
		t.Fatalf("uninstall must print exactly one retained-output note; got %d\n%s", len(notes), out)
	}
	if strings.Contains(notes[0], opencodeJSONCRel) {
		t.Errorf("--force removed the config, so the note must not claim one is on disk; got %q", notes[0])
	}
	assertManagedSweepRan(t, root)
}
