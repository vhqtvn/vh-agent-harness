package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/vhqtvn/vh-agent-harness/internal/runshape"
)

// --- the paths a step after the managed apply writes ----------------------------
//
// The apply's destination preflight used to see the staged paths and the
// lineage and origin records only. The steps that run AFTER the managed files
// have landed — the always-on context documents, the composed AGENTS.md, the
// proposals ledger, the rendered-outputs manifest — wrote with plain writes,
// so a symbolic link standing at one of them, or at a directory on the way to
// one, sent the write wherever it pointed: past the repository, and for the
// fleet past the allowlist, with no concurrent substitution involved. Both
// lines are pinned here: the preflight refuses before any write (preview and
// live alike, through update, install and the fleet), and each writer refuses
// on its own for an entry that changed under the run.

const (
	postApplyDocRel      = ".vh-agent-harness/docs/opencode-session-workflow.md"
	postApplyDocsDirRel  = ".vh-agent-harness/docs"
	postApplyLedgerRel   = ".vh-agent-harness/proposals.jsonl"
	postApplyManifestRel = ".vh-agent-harness/rendered-outputs.json"
	postApplyMissionRel  = ".vh-agent-harness/AGENTS.mission.md"
	postApplyAgentRel    = ".opencode/agents/build.md"

	postApplyDocClause      = postApplyDocRel + " is a symbolic link, not a regular file (an always-on context document would be written onto it)"
	postApplyDocsDirClause  = postApplyDocsDirRel + " is a symbolic link, not a directory (an always-on context document would be written into it)"
	postApplyAgentsMdClause = composedAgentsRel + " is a symbolic link, not a regular file (the composed AGENTS.md would be written onto it)"
)

// postApplySnapshot is the content of a sentinel — or the fact that nothing
// is at the path — so a run can be checked against it byte for byte.
func postApplySnapshot(t *testing.T, p string) (content string, present bool) {
	t.Helper()
	b, err := os.ReadFile(p)
	switch {
	case err == nil:
		return string(b), true
	case errors.Is(err, fs.ErrNotExist):
		return "", false
	}
	t.Fatalf("read the sentinel %s: %v", p, err)
	return "", false
}

// postApplySentinel writes a sentinel file under dir — a directory that is
// NOT the repository — with bytes nothing the harness writes could be
// mistaken for, and returns its path.
func postApplySentinel(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir beside the repository: %v", err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatalf("write the sentinel: %v", err)
	}
	return p
}

// postApplyReplaceWithLink removes the live entry (when one is there) and
// plants a symbolic link at live pointing at target: the link is the entry
// the harness must refuse.
func postApplyReplaceWithLink(t *testing.T, target, live string) {
	t.Helper()
	if info, err := os.Lstat(live); err == nil {
		if info.IsDir() {
			err = os.RemoveAll(live)
		} else {
			err = os.Remove(live)
		}
		if err != nil {
			t.Fatalf("remove the entry the link replaces: %v", err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("inspect the entry the link replaces: %v", err)
	}
	symlinkOrSkip(t, target, live)
}

// postApplyPlanted is what a row leaves behind for the run to be checked
// against: the sentinel whose content and presence must survive, a directory
// whose entries must survive, and the live path that must still be a link.
type postApplyPlanted struct {
	sentinel string
	dir      string
	entries  map[string]bool
	link     string
}

// postApplyRow is one entry at a path a step after the managed apply writes
// that a run must refuse: clause is the problem the refusal states, and plant
// arranges an INSTALLED repository (outside: a directory that is not the
// repository) and returns what must survive the run untouched.
type postApplyRow struct {
	name   string
	clause string
	plant  func(t *testing.T, root, outside string) postApplyPlanted
}

// postApplyRows is the entry matrix, shared by the update, the install and
// the fleet tests so every surface is proven to give the same refusal.
func postApplyRows() []postApplyRow {
	return []postApplyRow{
		{"a symbolic link at the always-on context document", postApplyDocClause, func(t *testing.T, root, outside string) postApplyPlanted {
			sentinel := postApplySentinel(t, outside, "sentinel.md", "another repository's document; must stay byte-identical\n")
			postApplyReplaceWithLink(t, sentinel, filepath.Join(root, filepath.FromSlash(postApplyDocRel)))
			return postApplyPlanted{sentinel: sentinel, link: filepath.Join(root, postApplyDocRel)}
		}},
		{"a dangling symbolic link at the always-on context document", postApplyDocClause, func(t *testing.T, root, outside string) postApplyPlanted {
			// The writer would have CREATED the link's target through it.
			target := filepath.Join(outside, "never-created.md")
			postApplyReplaceWithLink(t, target, filepath.Join(root, filepath.FromSlash(postApplyDocRel)))
			return postApplyPlanted{sentinel: target, link: filepath.Join(root, postApplyDocRel)}
		}},
		{"a symbolic link where the context documents' directory belongs", postApplyDocsDirClause, func(t *testing.T, root, outside string) postApplyPlanted {
			// The link points at a directory OUTSIDE the repository that
			// already holds a document of the same name: without the
			// preflight the materializer wrote the platform bytes over it.
			dir := filepath.Join(outside, "docs-target")
			sentinel := postApplySentinel(t, dir, "opencode-session-workflow.md", "another repository's context document; must stay byte-identical\n")
			postApplyReplaceWithLink(t, dir, filepath.Join(root, filepath.FromSlash(postApplyDocsDirRel)))
			return postApplyPlanted{sentinel: sentinel, dir: dir, entries: map[string]bool{"opencode-session-workflow.md": true}, link: filepath.Join(root, postApplyDocsDirRel)}
		}},
		{"a regular file where the context documents' directory belongs", postApplyDocsDirRel + " is a regular file, not a directory (an always-on context document would be written into it)", func(t *testing.T, root, _ string) postApplyPlanted {
			live := filepath.Join(root, filepath.FromSlash(postApplyDocsDirRel))
			if err := os.RemoveAll(live); err != nil {
				t.Fatalf("remove the documents directory: %v", err)
			}
			mustWrite(t, live, "a file where a directory belongs\n")
			return postApplyPlanted{sentinel: live}
		}},
		{"a symbolic link at the composed AGENTS.md", postApplyAgentsMdClause, func(t *testing.T, root, outside string) postApplyPlanted {
			// The composer writes AGENTS.md only where the mission source
			// adopts the split.
			mustWrite(t, filepath.Join(root, filepath.FromSlash(postApplyMissionRel)), "# Mission\nMISSION-MARKER\n")
			sentinel := postApplySentinel(t, outside, "sentinel-agents.md", "another repository's rules; must stay byte-identical\n")
			postApplyReplaceWithLink(t, sentinel, filepath.Join(root, composedAgentsRel))
			return postApplyPlanted{sentinel: sentinel, link: filepath.Join(root, composedAgentsRel)}
		}},
		{"a symbolic link at the proposals ledger", postApplyLedgerRel + " is a symbolic link, not a regular file (the proposal ledger would be written onto it)", func(t *testing.T, root, outside string) postApplyPlanted {
			sentinel := postApplySentinel(t, outside, "sentinel-ledger.jsonl", "another repository's ledger\n")
			postApplyReplaceWithLink(t, sentinel, filepath.Join(root, filepath.FromSlash(postApplyLedgerRel)))
			return postApplyPlanted{sentinel: sentinel, link: filepath.Join(root, postApplyLedgerRel)}
		}},
		{"a symbolic link at the rendered-outputs manifest", postApplyManifestRel + " is a symbolic link, not a regular file (the rendered-outputs manifest would be written onto it)", func(t *testing.T, root, outside string) postApplyPlanted {
			sentinel := postApplySentinel(t, outside, "sentinel-manifest.json", "another repository's manifest\n")
			postApplyReplaceWithLink(t, sentinel, filepath.Join(root, filepath.FromSlash(postApplyManifestRel)))
			return postApplyPlanted{sentinel: sentinel, link: filepath.Join(root, postApplyManifestRel)}
		}},
	}
}

// postApplyRefusal is the refusal the preflight gives for a path a step after
// the managed apply writes: the path and kind, what would have been written,
// "nothing was written", and the remedy for such a path — NOT the
// managed-path parenthetical (no deletion is kept, accept-platform is not the
// way back).
func postApplyRefusal(t *testing.T, err error, what, clause string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s must refuse over %s", what, clause)
	}
	for _, want := range []string{
		"nothing was written: a write made after the managed files would go through such an entry",
		clause,
		"Remove or move it aside by hand",
		"re-run `vh-agent-harness update`, which writes it again",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%s: the refusal must state %q; got %v", what, want, err)
		}
	}
	for _, notWant := range []string{"accept-platform", "keeps a removed managed path absent"} {
		if strings.Contains(err.Error(), notWant) {
			t.Errorf("%s: the remedy for a path written after the managed files is not the managed-path one; got %v", what, err)
		}
	}
}

// postApplyUntouched asserts that nothing the run could reach changed: the
// sentinel's content and presence are as before, the link is still a link,
// and the directory a link points at holds exactly the entries it held.
func postApplyUntouched(t *testing.T, what string, planted postApplyPlanted, before string, present bool) {
	t.Helper()
	if got, gotPresent := postApplySnapshot(t, planted.sentinel); got != before || gotPresent != present {
		t.Errorf("%s: whatever the link points at must be byte-identical afterwards (present %t → %t): %s", what, present, gotPresent, planted.sentinel)
	}
	if planted.link != "" {
		if info, err := os.Lstat(planted.link); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("%s: the link must be left as planted; err=%v mode=%v", what, err, info)
		}
	}
	if planted.dir == "" {
		return
	}
	ents, err := os.ReadDir(planted.dir)
	if err != nil {
		t.Fatalf("%s: read the linked directory: %v", what, err)
	}
	names := map[string]bool{}
	for _, e := range ents {
		names[e.Name()] = true
	}
	for name := range planted.entries {
		if !names[name] {
			t.Errorf("%s: the linked directory must still hold %s", what, name)
		}
		delete(names, name)
	}
	for name := range names {
		t.Errorf("%s: the linked directory must gain nothing; found %s", what, name)
	}
}

// postApplyDrift edits a managed file and re-records its origin, so the plan
// carries a genuine overwrite of it (fixOriginToLive): "nothing was written"
// is then a claim with something behind it.
func postApplyDrift(t *testing.T, root, rel string) {
	t.Helper()
	live := filepath.Join(root, filepath.FromSlash(rel))
	b, err := os.ReadFile(live)
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	if err := os.WriteFile(live, append(b, "drifted for the fixture\n"...), 0o644); err != nil {
		t.Fatalf("drift %s: %v", rel, err)
	}
	fixOriginToLive(t, root, rel)
}

// TestSeamApply_PostApplyDestination_RefusesBeforeAnyWrite extends the
// destination preflight's contract (TestSeamApply_NonRegularDestination_
// RefusesBeforeAnyWrite) to the paths a step after the managed apply writes.
// A symbolic link — or any non-regular entry — at one of them, or at the
// documents directory, refuses the WHOLE update before any write with the
// path, the kind, what would have been written and the remedy; the managed
// trees are byte-identical afterwards and so is whatever the link points at
// (a dangling link's target is never created); `update --dry-run` previews
// the same refusal. The control runs first: with regular destinations, the
// update applies as before and rewrites them.
func TestSeamApply_PostApplyDestination_RefusesBeforeAnyWrite(t *testing.T) {
	t.Run("control: regular destinations are rewritten as before", func(t *testing.T) {
		root := t.TempDir()
		seamInstallInto(t, root)
		mustWrite(t, filepath.Join(root, filepath.FromSlash(postApplyMissionRel)), "# Mission\nCONTROL-MISSION-MARKER\n")
		postApplyDrift(t, root, postApplyAgentRel)
		doc := filepath.Join(root, filepath.FromSlash(postApplyDocRel))
		docBefore, _ := postApplySnapshot(t, doc)
		if err := os.Remove(doc); err != nil {
			t.Fatalf("remove the context document: %v", err)
		}

		out, err := seamUpdateOut(t, root)
		if err != nil || !strings.Contains(out, "managed-overwrite") {
			t.Fatalf("update over regular destinations must apply as before; err=%v out:\n%s", err, out)
		}
		if b, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(postApplyAgentRel))); strings.Contains(string(b), "drifted for the fixture") {
			t.Errorf("the control's overwrite must have landed; out:\n%s", out)
		}
		if got, present := postApplySnapshot(t, doc); !present || got != docBefore {
			t.Errorf("the control must write the context document back with the same bytes; present=%t", present)
		}
		composed, err := os.ReadFile(filepath.Join(root, composedAgentsRel))
		if err != nil || !strings.Contains(string(composed), "CONTROL-MISSION-MARKER") {
			t.Errorf("the control must compose AGENTS.md over a regular file; err=%v", err)
		}
	})

	for _, row := range postApplyRows() {
		t.Run(row.name, func(t *testing.T) {
			root := t.TempDir()
			outside := t.TempDir()
			seamInstallInto(t, root)
			planted := row.plant(t, root, outside)
			postApplyDrift(t, root, postApplyAgentRel)
			before := harnessTreeDigest(t, root)
			sentinelBefore, sentinelPresent := postApplySnapshot(t, planted.sentinel)
			untouched := func(what string) {
				t.Helper()
				if got := harnessTreeDigest(t, root); got != before {
					t.Errorf("%s: a refused update must write nothing; the managed trees' digest was %s and is now %s", what, before, got)
				}
				postApplyUntouched(t, what, planted, sentinelBefore, sentinelPresent)
			}

			var out string
			var err error
			bounded(t, "update over "+row.name, func() { out, err = seamUpdateOut(t, root) })
			postApplyRefusal(t, err, "update", row.clause)
			if strings.Contains(out, "managed-overwrite") {
				t.Errorf("update: a refused run reports no overwrite; out:\n%s", out)
			}
			untouched("update")

			// The dry-run preview is the refusal the live run gives.
			withDryRun(t, true)
			var derr error
			bounded(t, "update --dry-run over "+row.name, func() { _, derr = seamUpdateOut(t, root) })
			withDryRun(t, false)
			postApplyRefusal(t, derr, "update --dry-run", row.clause)
			untouched("update --dry-run")
		})
	}

	t.Run("a staged path and a path written after the managed files are both named, each with its remedy", func(t *testing.T) {
		root := t.TempDir()
		outside := t.TempDir()
		seamInstallInto(t, root)
		agentSentinel := postApplySentinel(t, outside, "agent-sentinel.md", "must stay byte-identical\n")
		postApplyReplaceWithLink(t, agentSentinel, filepath.Join(root, filepath.FromSlash(postApplyAgentRel)))
		docPlanted := postApplyRows()[0].plant(t, root, outside)
		before := harnessTreeDigest(t, root)

		_, err := seamUpdateOut(t, root)
		if err == nil {
			t.Fatal("update must refuse over both entries")
		}
		for _, want := range []string{
			postApplyAgentRel + " is a symbolic link, not a regular file",
			postApplyDocClause,
			"2 live paths hold",
			"the plan would read, and the apply or a step after it would write",
			"nothing was written",
			"puts the platform bytes back",
			"a path a step after the apply writes is written again",
			"Remove or move each aside by hand",
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the mixed refusal must state %q; got %v", want, err)
			}
		}
		if got := harnessTreeDigest(t, root); got != before {
			t.Errorf("a refused update must write nothing")
		}
		if got, _ := postApplySnapshot(t, agentSentinel); got != "must stay byte-identical\n" {
			t.Errorf("the managed path's link target must be untouched")
		}
		postApplyUntouched(t, "mixed", docPlanted, "another repository's document; must stay byte-identical\n", true)
	})
}

// TestSeamInstall_PostApplyDestination_RefusesBeforeAnyWrite is the same
// contract at install's apply seam: a symbolic link at the context document
// destination of a greenfield target refuses the install — live and
// --dry-run alike — before anything is written, and the link's target stays
// byte-identical. The control runs first: regular destinations install as
// before.
func TestSeamInstall_PostApplyDestination_RefusesBeforeAnyWrite(t *testing.T) {
	install := func(t *testing.T, root string, dryRun bool) (string, error) {
		t.Helper()
		installFl = newInstallFlags()
		installFl.target = root
		installFl.dryRun = dryRun
		cmd, buf := newOutCmd()
		err := runInstall(cmd, []string{})
		return buf.String(), err
	}
	docSentinel := func(t *testing.T, root, outside string) string {
		t.Helper()
		sentinel := postApplySentinel(t, outside, "sentinel.md", "another repository's document; must stay byte-identical\n")
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(postApplyDocsDirRel)), 0o755); err != nil {
			t.Fatalf("mkdir the documents directory: %v", err)
		}
		postApplyReplaceWithLink(t, sentinel, filepath.Join(root, filepath.FromSlash(postApplyDocRel)))
		return sentinel
	}

	t.Run("control: a greenfield target installs as before", func(t *testing.T) {
		root := t.TempDir()
		if out, err := install(t, root, false); err != nil {
			t.Fatalf("install must apply as before; err=%v out:\n%s", err, out)
		}
		if info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(postApplyDocRel))); err != nil || !info.Mode().IsRegular() {
			t.Errorf("install must materialize the context document as a regular file; err=%v mode=%v", err, info)
		}
	})

	for _, dryRun := range []bool{false, true} {
		what := "install"
		if dryRun {
			what = "install --dry-run"
		}
		t.Run(what+" over a symbolic link at the always-on context document", func(t *testing.T) {
			root := t.TempDir()
			outside := t.TempDir()
			sentinel := docSentinel(t, root, outside)
			before := fleetTreeDigest(t, root)

			out, err := install(t, root, dryRun)
			postApplyRefusal(t, err, what, postApplyDocClause)
			if strings.Contains(out, "seam applied") {
				t.Errorf("%s: a refused run applies nothing; out:\n%s", what, out)
			}
			if got := fleetTreeDigest(t, root); got != before {
				t.Errorf("%s: a refused install must write nothing", what)
			}
			if got, _ := postApplySnapshot(t, sentinel); got != "another repository's document; must stay byte-identical\n" {
				t.Errorf("%s: the link's target must be byte-identical afterwards", what)
			}
		})
	}

	t.Run("install over a symbolic link where the context documents' directory belongs", func(t *testing.T) {
		root := t.TempDir()
		outside := t.TempDir()
		dir := filepath.Join(outside, "docs-target")
		sentinel := postApplySentinel(t, dir, "opencode-session-workflow.md", "another repository's context document; must stay byte-identical\n")
		if err := os.MkdirAll(filepath.Join(root, ".vh-agent-harness"), 0o755); err != nil {
			t.Fatalf("mkdir the harness directory: %v", err)
		}
		postApplyReplaceWithLink(t, dir, filepath.Join(root, filepath.FromSlash(postApplyDocsDirRel)))
		planted := postApplyPlanted{sentinel: sentinel, dir: dir, entries: map[string]bool{"opencode-session-workflow.md": true}, link: filepath.Join(root, postApplyDocsDirRel)}
		before := fleetTreeDigest(t, root)

		_, err := install(t, root, false)
		postApplyRefusal(t, err, "install", postApplyDocsDirClause)
		if got := fleetTreeDigest(t, root); got != before {
			t.Errorf("a refused install must write nothing")
		}
		postApplyUntouched(t, "install", planted, "another repository's context document; must stay byte-identical\n", true)
	})
}

// TestFleet_PostApplyDestination_IsThePreflightsRefusal is the fence the
// fleet states — no repository outside the allowlist is ever written — held
// against the paths a step after the managed apply writes. In allowlisted
// repository A a symbolic link stands at the context document (at the
// documents directory, at the composed AGENTS.md); it points into repository
// B, which is NOT allowlisted. Under preview and under apply alike the
// preflight's own refusal is what the operator reads, promptly, with nothing
// written: A's tree is byte-identical, B's tree is byte-identical, and B's
// sentinel is byte-identical (sha256 before and after).
func TestFleet_PostApplyDestination_IsThePreflightsRefusal(t *testing.T) {
	rows := []struct {
		name, clause string
		plant        func(t *testing.T, a, b string) (sentinel string, sentinelBody string)
	}{
		{"a symbolic link at the always-on context document", postApplyDocClause, func(t *testing.T, a, b string) (string, string) {
			const body = "repository B's sentinel; must stay byte-identical\n"
			sentinel := postApplySentinel(t, b, "sentinel.md", body)
			postApplyReplaceWithLink(t, sentinel, filepath.Join(a, filepath.FromSlash(postApplyDocRel)))
			return sentinel, body
		}},
		{"a symbolic link where the context documents' directory belongs", postApplyDocsDirClause, func(t *testing.T, a, b string) (string, string) {
			const body = "repository B's context document; must stay byte-identical\n"
			sentinel := postApplySentinel(t, b, "docs-target/opencode-session-workflow.md", body)
			postApplyReplaceWithLink(t, filepath.Dir(sentinel), filepath.Join(a, filepath.FromSlash(postApplyDocsDirRel)))
			return sentinel, body
		}},
		{"a symbolic link at the composed AGENTS.md", postApplyAgentsMdClause, func(t *testing.T, a, b string) (string, string) {
			const body = "repository B's rules; must stay byte-identical\n"
			mustWrite(t, filepath.Join(a, filepath.FromSlash(postApplyMissionRel)), "# Mission\nMISSION-MARKER\n")
			sentinel := postApplySentinel(t, b, "sentinel-agents.md", body)
			postApplyReplaceWithLink(t, sentinel, filepath.Join(a, composedAgentsRel))
			return sentinel, body
		}},
	}
	for _, row := range rows {
		for _, verb := range []string{fleetVerbPreview, fleetVerbApply} {
			t.Run(verb+" over "+row.name, func(t *testing.T) {
				f := newFleetFixture(t)
				// A alone is allowlisted; B, which holds the sentinel the
				// link points at, is not.
				fleetWriteAllowlist(t, f.xdg, fleetAllowlistJSON(fleetEntry(f.a)))
				sentinel, body := row.plant(t, f.a, f.b)
				aBefore, bBefore := fleetTreeDigest(t, f.a), fleetTreeDigest(t, f.b)
				sentinelBefore := fleetSha256(t, sentinel)

				var out string
				var err error
				bounded(t, "fleet "+verb+" over "+row.name, func() {
					out, err = executeCapture(t, []string{"fleet", verb})
				})
				fleetAssertSilentNonZero(t, err, out)
				line := fleetRepoLine(out, f.a)
				for _, want := range []string{"status=refused", "restart=-"} {
					if !strings.Contains(line, want) {
						t.Errorf("must report %s: %q", want, line)
					}
				}
				for _, want := range []string{row.clause, "nothing was written", "Remove or move it aside by hand"} {
					if !strings.Contains(out, want) {
						t.Errorf("the refusal must be the preflight's own, stating %q:\n%s", want, out)
					}
				}
				if strings.Contains(out, "live writes landed") || strings.Contains(out, fleetRestartGuidance) {
					t.Errorf("a refusal before any write carries no restart notice:\n%s", out)
				}
				if got := fleetTreeDigest(t, f.a); got != aBefore {
					t.Errorf("the allowlisted repository must be byte-identical afterwards")
				}
				if got := fleetTreeDigest(t, f.b); got != bBefore {
					t.Errorf("the repository outside the allowlist must be byte-identical afterwards")
				}
				if got := fleetSha256(t, sentinel); got != sentinelBefore {
					t.Errorf("repository B's sentinel must be byte-identical (sha256 %s → %s): %s", sentinelBefore, got, body)
				}
				if fleetRepoLine(out, f.b) != "" {
					t.Errorf("a repository outside the allowlist is never reported on:\n%s", out)
				}
			})
		}
	}
}

// TestSeamUpdate_LinkSwappedInAfterThePreflight_IsRefusedByTheWriter is the
// second line. The entry passes the preflight as a regular file (or a real
// directory) and is swapped for a link right before the live apply, at the
// seam's own fault hook — so the preflight has already let the run through
// and the managed writes land. The writer is what stands between the
// platform bytes and the link's target then: it refuses, names the path and
// the kind, and the target is byte-identical.
func TestSeamUpdate_LinkSwappedInAfterThePreflight_IsRefusedByTheWriter(t *testing.T) {
	type swapped struct {
		out, stderr string
		err         error
	}
	run := func(t *testing.T, root string, plant func(t *testing.T)) swapped {
		t.Helper()
		prev := seamApplyFaultHook
		seamApplyFaultHook = func(target string) {
			if prev != nil {
				prev(target)
			}
			if filepath.Clean(target) == filepath.Clean(root) {
				plant(t)
			}
		}
		t.Cleanup(func() { seamApplyFaultHook = prev })
		var got swapped
		var err error
		bounded(t, "update with the entry swapped in after the preflight", func() {
			got.stderr = captureStderr(t, func() { got.out, err = seamUpdateOut(t, root) })
		})
		got.err = err
		return got
	}

	t.Run("a link at the always-on context document", func(t *testing.T) {
		root := t.TempDir()
		outside := t.TempDir()
		seamInstallInto(t, root)
		const body = "another repository's document; must stay byte-identical\n"
		sentinel := postApplySentinel(t, outside, "sentinel.md", body)
		got := run(t, root, func(t *testing.T) {
			postApplyReplaceWithLink(t, sentinel, filepath.Join(root, filepath.FromSlash(postApplyDocRel)))
		})
		if got.err == nil {
			t.Fatalf("update must report the refused write; out:\n%s", got.out)
		}
		for _, want := range []string{
			"materialize always-on context docs: " + postApplyDocRel + " is a symbolic link, not a regular file; nothing was written there",
			"Remove or move it aside by hand",
			"re-run `vh-agent-harness update`, which writes it again",
		} {
			if !strings.Contains(got.err.Error(), want) {
				t.Errorf("the refused write must state %q; got %v", want, got.err)
			}
		}
		var kind *nonRegularWriteError
		if !errors.As(got.err, &kind) || kind.rel != postApplyDocRel {
			t.Errorf("the refused write must be a nonRegularWriteError naming the path; got %v", got.err)
		}
		postApplyUntouched(t, "swapped", postApplyPlanted{sentinel: sentinel, link: filepath.Join(root, postApplyDocRel)}, body, true)
	})

	t.Run("a link where the context documents' directory belongs", func(t *testing.T) {
		root := t.TempDir()
		outside := t.TempDir()
		seamInstallInto(t, root)
		const body = "another repository's context document; must stay byte-identical\n"
		dir := filepath.Join(outside, "docs-target")
		sentinel := postApplySentinel(t, dir, "opencode-session-workflow.md", body)
		got := run(t, root, func(t *testing.T) {
			postApplyReplaceWithLink(t, dir, filepath.Join(root, filepath.FromSlash(postApplyDocsDirRel)))
		})
		if got.err == nil {
			t.Fatalf("update must report the refused write; out:\n%s", got.out)
		}
		for _, want := range []string{
			"materialize always-on context docs: " + postApplyDocsDirRel + " is a symbolic link, not a directory; nothing was written there",
			"Remove or move it aside by hand",
		} {
			if !strings.Contains(got.err.Error(), want) {
				t.Errorf("the refused write must state %q; got %v", want, got.err)
			}
		}
		postApplyUntouched(t, "swapped", postApplyPlanted{sentinel: sentinel, dir: dir, entries: map[string]bool{"opencode-session-workflow.md": true}, link: filepath.Join(root, postApplyDocsDirRel)}, body, true)
	})

	t.Run("a link at the composed AGENTS.md", func(t *testing.T) {
		root := t.TempDir()
		outside := t.TempDir()
		seamInstallInto(t, root)
		mustWrite(t, filepath.Join(root, filepath.FromSlash(postApplyMissionRel)), "# Mission\nMISSION-MARKER\n")
		const body = "another repository's rules; must stay byte-identical\n"
		sentinel := postApplySentinel(t, outside, "sentinel-agents.md", body)
		got := run(t, root, func(t *testing.T) {
			postApplyReplaceWithLink(t, sentinel, filepath.Join(root, composedAgentsRel))
		})
		// The compose is a warned side effect: the update itself succeeds.
		if got.err != nil {
			t.Fatalf("a refused compose is a warning, not a failed update; err=%v out:\n%s", got.err, got.out)
		}
		for _, want := range []string{
			"seam: warning: AGENTS.md compose failed: compose AGENTS.md: " + composedAgentsRel + " is a symbolic link, not a regular file; nothing was written there",
			"Remove or move it aside by hand",
		} {
			if !strings.Contains(got.stderr, want) {
				t.Errorf("the refused compose must be warned with %q; stderr:\n%s", want, got.stderr)
			}
		}
		postApplyUntouched(t, "swapped", postApplyPlanted{sentinel: sentinel, link: filepath.Join(root, composedAgentsRel)}, body, true)
	})
}

// TestPostApplyWriters_RefuseANonRegularEntry exercises the writers
// themselves, under both forms of the shared no-follow write: a link at the
// destination is refused by kind with the remedy, the link's target is
// byte-identical, a dangling link's target is never created, a link (or a
// file) where the documents directory belongs is refused, and regular
// destinations are written as before.
func TestPostApplyWriters_RefuseANonRegularEntry(t *testing.T) {
	platformForm := writeAcceptLiveNoFollow
	forms := []struct {
		name  string
		write func(string, []byte, os.FileMode) error
	}{
		{"platform form", platformForm},
		{"rename form", writeAcceptLiveByRename},
	}
	for _, form := range forms {
		t.Run(form.name, func(t *testing.T) {
			realWrite := writeAcceptLiveNoFollow
			t.Cleanup(func() { writeAcceptLiveNoFollow = realWrite })
			writeAcceptLiveNoFollow = form.write

			refuses := func(t *testing.T, err error, want string) {
				t.Helper()
				var kind *nonRegularWriteError
				if !errors.As(err, &kind) {
					t.Fatalf("the write must refuse with a nonRegularWriteError; got %v", err)
				}
				if !errors.Is(err, errAcceptNonRegularEntry) {
					t.Errorf("the refusal must carry the no-follow writer's sentinel; got %v", err)
				}
				for _, s := range []string{want, "; nothing was written there", "Remove or move it aside by hand", "re-run `vh-agent-harness update`, which writes it again"} {
					if !strings.Contains(err.Error(), s) {
						t.Errorf("the refusal must state %q; got %v", s, err)
					}
				}
			}

			t.Run("materializeContextDocs over a link at the document", func(t *testing.T) {
				target, outside := t.TempDir(), t.TempDir()
				fleetMkdir(t, filepath.Join(target, filepath.FromSlash(postApplyDocsDirRel)))
				const body = "another repository's document; must stay byte-identical\n"
				sentinel := postApplySentinel(t, outside, "sentinel.md", body)
				postApplyReplaceWithLink(t, sentinel, filepath.Join(target, filepath.FromSlash(postApplyDocRel)))

				_, err := materializeContextDocs(target)
				refuses(t, err, postApplyDocRel+" is a symbolic link, not a regular file")
				postApplyUntouched(t, "materialize", postApplyPlanted{sentinel: sentinel, link: filepath.Join(target, postApplyDocRel)}, body, true)
			})

			t.Run("materializeContextDocs over a dangling link at the document", func(t *testing.T) {
				target, outside := t.TempDir(), t.TempDir()
				fleetMkdir(t, filepath.Join(target, filepath.FromSlash(postApplyDocsDirRel)))
				target2 := filepath.Join(outside, "never-created.md")
				postApplyReplaceWithLink(t, target2, filepath.Join(target, filepath.FromSlash(postApplyDocRel)))

				_, err := materializeContextDocs(target)
				refuses(t, err, postApplyDocRel+" is a symbolic link, not a regular file")
				postApplyUntouched(t, "materialize", postApplyPlanted{sentinel: target2, link: filepath.Join(target, postApplyDocRel)}, "", false)
			})

			t.Run("materializeContextDocs over a link where the documents directory belongs", func(t *testing.T) {
				target, outside := t.TempDir(), t.TempDir()
				fleetMkdir(t, filepath.Join(target, runshape.DirName))
				const body = "another repository's context document; must stay byte-identical\n"
				dir := filepath.Join(outside, "docs-target")
				sentinel := postApplySentinel(t, dir, "opencode-session-workflow.md", body)
				postApplyReplaceWithLink(t, dir, filepath.Join(target, filepath.FromSlash(postApplyDocsDirRel)))

				_, err := materializeContextDocs(target)
				var kind *nonRegularWriteError
				if !errors.As(err, &kind) {
					t.Fatalf("the write must refuse with a nonRegularWriteError; got %v", err)
				}
				for _, s := range []string{postApplyDocsDirRel + " is a symbolic link, not a directory", "; nothing was written there", "Remove or move it aside by hand"} {
					if !strings.Contains(err.Error(), s) {
						t.Errorf("the refusal must state %q; got %v", s, err)
					}
				}
				postApplyUntouched(t, "materialize", postApplyPlanted{sentinel: sentinel, dir: dir, entries: map[string]bool{"opencode-session-workflow.md": true}, link: filepath.Join(target, postApplyDocsDirRel)}, body, true)
			})

			t.Run("materializeContextDocs over a regular file where the documents directory belongs", func(t *testing.T) {
				target := t.TempDir()
				fleetMkdir(t, filepath.Join(target, runshape.DirName))
				live := filepath.Join(target, filepath.FromSlash(postApplyDocsDirRel))
				mustWrite(t, live, "a file where a directory belongs\n")

				_, err := materializeContextDocs(target)
				var kind *nonRegularWriteError
				if !errors.As(err, &kind) || !strings.Contains(err.Error(), postApplyDocsDirRel+" is a regular file, not a directory") {
					t.Fatalf("the write must refuse a file where the directory belongs; got %v", err)
				}
				postApplyUntouched(t, "materialize", postApplyPlanted{sentinel: live}, "a file where a directory belongs\n", true)
			})

			t.Run("materializeContextDocs over regular destinations writes as before", func(t *testing.T) {
				target := t.TempDir()
				written, err := materializeContextDocs(target)
				if err != nil {
					t.Fatalf("materialize over a plain target: %v", err)
				}
				if len(written) != len(contextDocKeys) || written[0] != contextDocRel(contextDocKeys[0]) {
					t.Errorf("the written paths must be the context documents' relative paths; got %v", written)
				}
				info, err := os.Lstat(filepath.Join(target, filepath.FromSlash(written[0])))
				if err != nil || !info.Mode().IsRegular() {
					t.Errorf("the document must land as a regular file; err=%v mode=%v", err, info)
				}
				// A second materialization rewrites it with the same bytes.
				before := fileSHA256Hex(t, filepath.Join(target, filepath.FromSlash(written[0])))
				if _, err := materializeContextDocs(target); err != nil {
					t.Fatalf("re-materialize: %v", err)
				}
				if got := fileSHA256Hex(t, filepath.Join(target, filepath.FromSlash(written[0]))); got != before {
					t.Errorf("a steady materialization must be byte-stable; sha256 %s → %s", before, got)
				}
			})

			t.Run("composeAgentsMd over a link at AGENTS.md", func(t *testing.T) {
				target, outside := t.TempDir(), t.TempDir()
				src := srcDir(t, target)
				mustWrite(t, filepath.Join(src, "AGENTS.core.md"), "# Core Rules\n")
				mustWrite(t, filepath.Join(src, "AGENTS.mission.md"), "# Mission\nMISSION-MARKER\n")
				const body = "another repository's rules; must stay byte-identical\n"
				sentinel := postApplySentinel(t, outside, "sentinel-agents.md", body)
				postApplyReplaceWithLink(t, sentinel, filepath.Join(target, composedAgentsRel))

				err := composeAgentsMd(target)
				if err == nil {
					t.Fatal("the compose must refuse a link at AGENTS.md")
				}
				for _, s := range []string{
					"compose AGENTS.md: " + composedAgentsRel + " is a symbolic link, not a regular file",
					"; nothing was written there",
					"Remove or move it aside by hand",
				} {
					if !strings.Contains(err.Error(), s) {
						t.Errorf("the compose must refuse a link at AGENTS.md by kind, stating %q; got %v", s, err)
					}
				}
				var kind *nonRegularWriteError
				if !errors.As(err, &kind) || kind.rel != composedAgentsRel {
					t.Errorf("the refusal must be a nonRegularWriteError naming the path; got %v", err)
				}
				postApplyUntouched(t, "compose", postApplyPlanted{sentinel: sentinel, link: filepath.Join(target, composedAgentsRel)}, body, true)
			})

			t.Run("composeAgentsMd over a regular AGENTS.md writes as before", func(t *testing.T) {
				target := t.TempDir()
				src := srcDir(t, target)
				mustWrite(t, filepath.Join(src, "AGENTS.core.md"), "# Core Rules\n")
				mustWrite(t, filepath.Join(src, "AGENTS.mission.md"), "# Mission\nMISSION-MARKER\n")
				if err := composeAgentsMd(target); err != nil {
					t.Fatalf("compose over a plain target: %v", err)
				}
				mustWrite(t, filepath.Join(src, "AGENTS.mission.md"), "# Mission\nMISSION-MARKER-2\n")
				if err := composeAgentsMd(target); err != nil {
					t.Fatalf("re-compose: %v", err)
				}
				if got, _ := os.ReadFile(filepath.Join(target, composedAgentsRel)); !strings.Contains(string(got), "MISSION-MARKER-2") {
					t.Errorf("a regular AGENTS.md must be rewritten; got %q", got)
				}
			})
		})
	}
}

// TestSeedRunShapeDefault_DanglingLinkIsPresent_NeverFollowed pins the
// presence check of the run-shape seed: os.Stat read a DANGLING link as
// absent, and the seed then created the link's target through it. Existence
// is os.Lstat now, so an entry of any kind at the path is present and is
// left alone; a link that resolves to a file is left alone too; an absent
// path is seeded and a present file kept.
func TestSeedRunShapeDefault_DanglingLinkIsPresent_NeverFollowed(t *testing.T) {
	rel := filepath.ToSlash(filepath.Join(runshape.DirName, runshape.FileName))
	t.Run("a dangling link", func(t *testing.T) {
		target, outside := t.TempDir(), t.TempDir()
		fleetMkdir(t, filepath.Join(target, runshape.DirName))
		never := filepath.Join(outside, "never-created.yml")
		postApplyReplaceWithLink(t, never, filepath.Join(target, filepath.FromSlash(rel)))
		if err := seedRunShapeDefault(target); err != nil {
			t.Fatalf("seed over a dangling link: %v", err)
		}
		postApplyUntouched(t, "seed", postApplyPlanted{sentinel: never, link: filepath.Join(target, filepath.FromSlash(rel))}, "", false)
	})
	t.Run("a link to an existing file", func(t *testing.T) {
		target, outside := t.TempDir(), t.TempDir()
		fleetMkdir(t, filepath.Join(target, runshape.DirName))
		const body = "backend: docker-compose\n"
		kept := postApplySentinel(t, outside, "shared-run-shape.yml", body)
		postApplyReplaceWithLink(t, kept, filepath.Join(target, filepath.FromSlash(rel)))
		if err := seedRunShapeDefault(target); err != nil {
			t.Fatalf("seed over a link to a file: %v", err)
		}
		postApplyUntouched(t, "seed", postApplyPlanted{sentinel: kept, link: filepath.Join(target, filepath.FromSlash(rel))}, body, true)
	})
	t.Run("an absent path is seeded, a present file is kept", func(t *testing.T) {
		target := t.TempDir()
		fleetMkdir(t, filepath.Join(target, runshape.DirName))
		if err := seedRunShapeDefault(target); err != nil {
			t.Fatalf("seed an absent path: %v", err)
		}
		live := filepath.Join(target, filepath.FromSlash(rel))
		seeded, _ := postApplySnapshot(t, live)
		if seeded != defaultRunShapeSeed {
			t.Errorf("the seed must land with the default bytes; got %q", seeded)
		}
		mustWrite(t, live, "backend: proxy\n")
		if err := seedRunShapeDefault(target); err != nil {
			t.Fatalf("seed over a present file: %v", err)
		}
		if got, _ := postApplySnapshot(t, live); got != "backend: proxy\n" {
			t.Errorf("a present run-shape must be kept byte-for-byte; got %q", got)
		}
	})
}

// TestPostApplyWrites_ListsEveryPathWrittenAfterTheManagedFiles pins the set
// the preflight inspects beside the staged paths: the context documents, the
// proposal ledger and the rendered-outputs manifest always; the composed
// AGENTS.md exactly when the composer will write it — a mission source that
// resolves to a regular file, through a link or not, and never a dangling
// one. The run-shape seed and the agent-model selectors are never listed:
// they are written only where nothing is.
func TestPostApplyWrites_ListsEveryPathWrittenAfterTheManagedFiles(t *testing.T) {
	rels := func(writes []applyWrite) []string {
		out := make([]string, 0, len(writes))
		for _, w := range writes {
			out = append(out, w.rel)
		}
		return out
	}
	join := func(parts ...string) string { return strings.Join(parts, "\n") }

	t.Run("without a mission source", func(t *testing.T) {
		target := t.TempDir()
		writes, err := postApplyWrites(target)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{postApplyLedgerRel, postApplyManifestRel}
		for _, key := range contextDocKeys {
			want = append(want, contextDocRel(key))
		}
		sort.Strings(want)
		if got := join(rels(writes)...); got != join(want...) {
			t.Errorf("postApplyWrites must list the context documents, the ledger and the manifest; got:\n%s\nwant:\n%s", got, join(want...))
		}
		for _, w := range writes {
			if w.what == "" {
				t.Errorf("every path written after the managed files names its write; %q names none", w.rel)
			}
		}
		if agentsMdWillBeComposed(target) {
			t.Errorf("AGENTS.md is composed only with a mission source")
		}
	})
	for _, row := range []struct {
		name  string
		plant func(t *testing.T, target, outside string)
		want  bool
	}{
		{"a regular mission source", func(t *testing.T, target, _ string) {
			fleetMkdir(t, filepath.Join(target, runshape.DirName))
			mustWrite(t, filepath.Join(target, filepath.FromSlash(postApplyMissionRel)), "# Mission\n")
		}, true},
		{"a mission source through a link to a regular file", func(t *testing.T, target, outside string) {
			kept := postApplySentinel(t, outside, "mission.md", "# Mission\n")
			postApplyReplaceWithLink(t, kept, filepath.Join(target, filepath.FromSlash(postApplyMissionRel)))
		}, true},
		{"a dangling mission link", func(t *testing.T, target, outside string) {
			postApplyReplaceWithLink(t, filepath.Join(outside, "nowhere.md"), filepath.Join(target, filepath.FromSlash(postApplyMissionRel)))
		}, false},
	} {
		t.Run(row.name, func(t *testing.T) {
			target, outside := t.TempDir(), t.TempDir()
			fleetMkdir(t, filepath.Join(target, runshape.DirName))
			row.plant(t, target, outside)
			if got := agentsMdWillBeComposed(target); got != row.want {
				t.Errorf("agentsMdWillBeComposed = %t, want %t", got, row.want)
			}
			writes, err := postApplyWrites(target)
			if err != nil {
				t.Fatal(err)
			}
			listed := false
			for _, w := range writes {
				if w.rel == composedAgentsRel {
					listed = true
					if w.what != "the composed AGENTS.md" {
						t.Errorf("the refusal names the composed AGENTS.md; got %q", w.what)
					}
				}
			}
			if listed != row.want {
				t.Errorf("AGENTS.md is listed exactly when the composer writes it; listed=%t want=%t", listed, row.want)
			}
		})
	}
}

// TestEnsureRealDir_CreatesAndRefuses pins the directory maker the
// materializer uses: absent components are created, a real directory is
// kept, and a link — to a directory or dangling — or a file on the way is
// refused by kind.
func TestEnsureRealDir_CreatesAndRefuses(t *testing.T) {
	t.Run("absent components are created as real directories", func(t *testing.T) {
		root := t.TempDir()
		if err := ensureRealDir(root, "a/b/c"); err != nil {
			t.Fatalf("ensureRealDir: %v", err)
		}
		if err := ensureRealDir(root, "a/b/c"); err != nil {
			t.Fatalf("ensureRealDir over the directories it made: %v", err)
		}
		for _, rel := range []string{"a", "a/b", "a/b/c"} {
			if info, err := os.Lstat(filepath.Join(root, rel)); err != nil || !info.IsDir() {
				t.Errorf("%s must be a real directory; err=%v mode=%v", rel, err, info)
			}
		}
		if err := ensureRealDir(root, ""); err != nil {
			t.Errorf("the root itself needs nothing: %v", err)
		}
	})
	for _, row := range []struct {
		name, want string
		plant      func(t *testing.T, root, outside string)
	}{
		{"a link to a directory", "a/b is a symbolic link, not a directory", func(t *testing.T, root, outside string) {
			fleetMkdir(t, filepath.Join(root, "a"))
			fleetMkdir(t, outside)
			postApplyReplaceWithLink(t, outside, filepath.Join(root, "a", "b"))
		}},
		{"a dangling link", "a/b is a symbolic link, not a directory", func(t *testing.T, root, outside string) {
			fleetMkdir(t, filepath.Join(root, "a"))
			postApplyReplaceWithLink(t, filepath.Join(outside, "nowhere"), filepath.Join(root, "a", "b"))
		}},
		{"a regular file", "a/b is a regular file, not a directory", func(t *testing.T, root, _ string) {
			fleetMkdir(t, filepath.Join(root, "a"))
			mustWrite(t, filepath.Join(root, "a", "b"), "a file\n")
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			root, outside := t.TempDir(), t.TempDir()
			row.plant(t, root, outside)
			err := ensureRealDir(root, "a/b/c")
			if err == nil || !strings.Contains(err.Error(), row.want) || !strings.Contains(err.Error(), "; nothing was written there") {
				t.Fatalf("ensureRealDir must refuse %q by kind; got %v", row.want, err)
			}
			if entries, _ := os.ReadDir(outside); len(entries) != 0 {
				t.Errorf("nothing may be created through the entry; found %d entries outside", len(entries))
			}
			if _, serr := os.Lstat(filepath.Join(root, "a", "b", "c")); serr == nil {
				t.Errorf("the directory must not be created; err=%v", serr)
			}
		})
	}
}
