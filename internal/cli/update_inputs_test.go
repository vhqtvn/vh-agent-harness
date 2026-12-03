package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vhqtvn/vh-agent-harness/internal/runshape"
	"github.com/vhqtvn/vh-agent-harness/internal/substrate"
)

// The three project inputs the update path reads — the mission source, the
// docs overrides, the project config — used to be opened by a plain read, so
// a named pipe at any of them blocked `update` (and the fleet's sequential
// loop behind it) until a writer appeared. They now go through the
// inspect-first reader (readProjectInput), and the run refuses before any
// write. These tests pin both halves: the reader never opens what is not a
// regular file, and the refusal is the update path's own, prompt and with the
// tree unchanged. Every call that could block runs under bounded().

// projectInputFIFO replaces whatever sits at the repository-relative input rel
// under root with a named pipe, and returns the function that puts the
// original entry back (a regular file with its bytes; nothing when it was
// absent).
func projectInputFIFO(t *testing.T, root, rel string) (restore func()) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	fleetMkdir(t, filepath.Dir(p))
	var orig []byte
	if info, err := os.Lstat(p); err == nil {
		if !info.Mode().IsRegular() {
			t.Fatalf("fixture guard: a regular file or nothing must sit at %s; mode=%v", rel, info.Mode())
		}
		orig = mustRead(t, p)
		if err := os.Remove(p); err != nil {
			t.Fatalf("remove %s: %v", rel, err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("inspect %s: %v", rel, err)
	}
	mkfifo(t, p)
	return func() {
		t.Helper()
		if err := os.Remove(p); err != nil {
			t.Fatalf("remove the named pipe at %s: %v", rel, err)
		}
		if orig != nil {
			if err := os.WriteFile(p, orig, 0o644); err != nil {
				t.Fatalf("restore %s: %v", rel, err)
			}
		}
	}
}

// assertProjectInputRefusal asserts err is the typed project-input refusal for
// rel, naming the kind and the remedy.
func assertProjectInputRefusal(t *testing.T, what, rel, kind string, err error) {
	t.Helper()
	if !errors.Is(err, errNonRegularInput) {
		t.Fatalf("%s: want the project-input refusal, got %v", what, err)
	}
	for _, want := range []string{rel + " is " + kind + ", not a regular file", "Remove or move the entry aside by hand"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%s: the refusal must carry %q; got %v", what, want, err)
		}
	}
}

// assertStillFIFO asserts the named pipe at p was left as planted.
func assertStillFIFO(t *testing.T, p string) {
	t.Helper()
	if info, lerr := os.Lstat(p); lerr != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Errorf("the named pipe must be left exactly as it was; err=%v mode=%v", lerr, info)
	}
}

// TestProjectInput_Reader_Rules pins readProjectInput: a regular file is read
// (through a symbolic link to one, as it always was); an absent input — a
// dangling link included — reads as absent; everything else that is not a
// regular file is the typed refusal, and nothing is opened to find out.
func TestProjectInput_Reader_Rules(t *testing.T) {
	rel := projectConfigRel
	root := t.TempDir()
	p := filepath.Join(root, filepath.FromSlash(rel))
	fleetMkdir(t, filepath.Dir(p))

	if raw, present, err := readProjectInput(root, rel); raw != nil || present || err != nil {
		t.Errorf("an absent input must read as absent; got %q %v %v", raw, present, err)
	}
	if raw, present, err := readProjectInput("", rel); raw != nil || present || err != nil {
		t.Errorf("no target must read as absent; got %q %v %v", raw, present, err)
	}

	if err := os.WriteFile(p, []byte("regular"), 0o644); err != nil {
		t.Fatalf("write a regular input: %v", err)
	}
	if raw, present, err := readProjectInput(root, rel); string(raw) != "regular" || !present || err != nil {
		t.Errorf("a regular input must be read; got %q %v %v", raw, present, err)
	}

	// A symbolic link to a regular file: followed, as every project input
	// always was (a dotfiles manager keeps the real file elsewhere).
	elsewhere := filepath.Join(t.TempDir(), "real.json")
	if err := os.WriteFile(elsewhere, []byte("through the link"), 0o644); err != nil {
		t.Fatalf("write the link target: %v", err)
	}
	if err := os.Remove(p); err != nil {
		t.Fatalf("remove the regular input: %v", err)
	}
	symlinkOrSkip(t, elsewhere, p)
	var raw []byte
	var present bool
	var err error
	bounded(t, "the project-input reader over a symbolic link to a regular file", func() {
		raw, present, err = readProjectInput(root, rel)
	})
	if string(raw) != "through the link" || !present || err != nil {
		t.Errorf("a symbolic link to a regular file must be read through; got %q %v %v", raw, present, err)
	}

	// A symbolic link to a named pipe: the target is inspected and never
	// opened — the refusal names both the link and what it points at.
	if err := os.Remove(elsewhere); err != nil {
		t.Fatalf("remove the link target: %v", err)
	}
	mkfifo(t, elsewhere)
	bounded(t, "the project-input reader over a symbolic link to a named pipe", func() {
		raw, present, err = readProjectInput(root, rel)
	})
	if raw != nil || present {
		t.Errorf("nothing may be read through a link to a named pipe; got %q %v", raw, present)
	}
	assertProjectInputRefusal(t, "a symbolic link to a named pipe", rel, "a symbolic link to a named pipe", err)

	// A dangling link reads as absent, as it always did.
	if err := os.Remove(elsewhere); err != nil {
		t.Fatalf("remove the named pipe: %v", err)
	}
	bounded(t, "the project-input reader over a dangling symbolic link", func() {
		raw, present, err = readProjectInput(root, rel)
	})
	if raw != nil || present || err != nil {
		t.Errorf("a dangling link must read as absent; got %q %v %v", raw, present, err)
	}
	if err := os.Remove(p); err != nil {
		t.Fatalf("remove the link: %v", err)
	}

	// A directory where the file belongs.
	if err := os.Mkdir(p, 0o755); err != nil {
		t.Fatalf("plant a directory at the input path: %v", err)
	}
	bounded(t, "the project-input reader over a directory at the input path", func() {
		_, _, err = readProjectInput(root, rel)
	})
	assertProjectInputRefusal(t, "a directory at the input path", rel, "a directory", err)
	if err := os.Remove(p); err != nil {
		t.Fatalf("remove the directory: %v", err)
	}

	// A named pipe: inspected, never opened.
	mkfifo(t, p)
	bounded(t, "the project-input reader over a named pipe at the input path", func() {
		raw, present, err = readProjectInput(root, rel)
	})
	if raw != nil || present {
		t.Errorf("nothing may be read from a named pipe; got %q %v", raw, present)
	}
	assertProjectInputRefusal(t, "a named pipe at the input path", rel, "a named pipe", err)
}

// TestProjectInput_FIFO_UpdateRefusesPromptly: a named pipe at any of the
// three inputs refuses `update` — the live run and the dry-run preview alike —
// promptly, with the path, the kind and the remedy, before any other line is
// printed and with nothing written. Each row has its own control on both
// sides: the same fixture updates cleanly before the pipe is planted and
// after the original entry is put back.
func TestProjectInput_FIFO_UpdateRefusesPromptly(t *testing.T) {
	for _, rel := range projectInputRels {
		t.Run(rel, func(t *testing.T) {
			root := t.TempDir()
			seamInstallInto(t, root)
			for _, dry := range []bool{false, true} {
				withDryRun(t, dry)
				if out, err := seamUpdateOut(t, root); err != nil {
					t.Fatalf("control (dry-run=%v): update must succeed over the fixture; got %v\n%s", dry, err, out)
				}
			}

			p := filepath.Join(root, filepath.FromSlash(rel))
			restore := projectInputFIFO(t, root, rel)
			before := fleetTreeDigest(t, root)
			for _, dry := range []bool{false, true} {
				withDryRun(t, dry)
				var out string
				var err error
				bounded(t, fmt.Sprintf("update (dry-run=%v) over a named pipe at %s", dry, rel), func() {
					out, err = seamUpdateOut(t, root)
				})
				assertProjectInputRefusal(t, fmt.Sprintf("update (dry-run=%v)", dry), rel, "a named pipe", err)
				if want := "update: refusing to run: nothing was written: "; !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal must be the update path's own and state that nothing was written; want %q; got %v", want, err)
				}
				if strings.Contains(err.Error(), root) {
					t.Errorf("the refusal must name the input by its repository-relative path, never a resolved one: %v", err)
				}
				// The refusal is the command's error, reported on the error
				// stream exactly once (reportRunErrToStderr); no report line
				// and no warning may precede it.
				lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
				if len(lines) != 1 || !strings.HasPrefix(lines[0], "error: update: refusing to run: nothing was written: "+rel+" is a named pipe") {
					t.Errorf("the refusal must be the only line printed; got %d line(s):\n%s", len(lines), out)
				}
			}
			if got := fleetTreeDigest(t, root); got != before {
				t.Errorf("a refusal must write nothing; the tree digest was %s and is now %s", before, got)
			}
			assertStillFIFO(t, p)

			restore()
			withDryRun(t, false)
			if out, err := seamUpdateOut(t, root); err != nil {
				t.Fatalf("control (restored): update must succeed again; got %v\n%s", err, out)
			}
		})
	}
}

// TestProjectInput_FIFO_FleetRefusesPromptly: the same three inputs through
// the fleet. `fleet preview` and `fleet apply` both refuse promptly with
// status=refused, the reason carrying the path, the kind and the remedy, no
// restart (nothing was written), and the tree byte-identical across the two
// refusals.
func TestProjectInput_FIFO_FleetRefusesPromptly(t *testing.T) {
	for _, rel := range projectInputRels {
		t.Run(rel, func(t *testing.T) {
			xdg := fleetIsolate(t)
			root := fleetHealthyRepo(t, xdg)
			fleetWriteAllowlist(t, xdg, fleetAllowlistJSON(fleetEntry(root)))

			p := filepath.Join(root, filepath.FromSlash(rel))
			restore := projectInputFIFO(t, root, rel)
			defer restore()
			before := fleetTreeDigest(t, root)
			for _, verb := range []string{fleetVerbPreview, fleetVerbApply} {
				var out string
				var err error
				bounded(t, "fleet "+verb+" over a named pipe at "+rel, func() {
					out, err = executeCapture(t, []string{"fleet", verb})
				})
				fleetAssertSilentNonZero(t, err, out)
				line := fleetRepoLine(out, root)
				if !strings.Contains(line, "status="+fleetStatusRefused) || !strings.Contains(line, "restart=-") {
					t.Errorf("%s: the repository must be refused with no restart; line %q\n%s", verb, line, out)
				}
				for _, want := range []string{rel + " is a named pipe, not a regular file", "Remove or move the entry aside by hand", "refused=1"} {
					if !strings.Contains(out, want) {
						t.Errorf("%s: the report must carry %q:\n%s", verb, want, out)
					}
				}
				if strings.Contains(out, "failed=1") || strings.Contains(out, "incomplete=1") {
					t.Errorf("%s: a refusal is neither a failure nor an incomplete apply:\n%s", verb, out)
				}
				if strings.Contains(out, p) {
					t.Errorf("%s: the reason must name the input by its repository-relative path, never a resolved one:\n%s", verb, out)
				}
			}
			if got := fleetTreeDigest(t, root); got != before {
				t.Errorf("a refusal must write nothing; the tree digest was %s and is now %s", before, got)
			}
			assertStillFIFO(t, p)
		})
	}
}

// TestProjectInput_FIFO_TheApplyCarriesTheInspection: install reaches the
// apply without passing through executeRepoUpdate, so seamApply inspects the
// inputs itself — a named pipe at one of them refuses the apply (live and
// dry-run) with nothing written and a nil report.
func TestProjectInput_FIFO_TheApplyCarriesTheInspection(t *testing.T) {
	for _, rel := range projectInputRels {
		t.Run(rel, func(t *testing.T) {
			root := t.TempDir()
			seamInstallInto(t, root)
			restore := projectInputFIFO(t, root, rel)
			defer restore()
			before := fleetTreeDigest(t, root)
			for _, dry := range []bool{false, true} {
				var err error
				bounded(t, fmt.Sprintf("seamApply (dry-run=%v) over a named pipe at %s", dry, rel), func() {
					var rep *substrate.ApplyReport
					rep, _, err = seamApply(SeamApplyOptions{Target: root, Answers: installRenderAnswers(root), DryRun: dry})
					if rep != nil {
						t.Errorf("a refused apply must carry no report; got %+v", rep)
					}
				})
				assertProjectInputRefusal(t, fmt.Sprintf("seamApply (dry-run=%v)", dry), rel, "a named pipe", err)
				if want := "seam: refusing to apply: nothing was written: "; !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal must be the apply's own and state that nothing was written; want %q; got %v", want, err)
				}
			}
			if got := fleetTreeDigest(t, root); got != before {
				t.Errorf("a refusal must write nothing; the tree digest was %s and is now %s", before, got)
			}
		})
	}
}

// TestProjectInput_ReadersWithoutAnErrorChannel: the readers that cannot
// carry an error never block and never misreport. projectConfigAnswers reads
// the entry as the absent config; the UNRESOLVED-token warning names the entry
// instead of claiming the config is missing; the readers that can carry it
// return the typed refusal (the docs overrides, and the composition's core
// source, which doctor reads); `docs` refuses with it; and the inspection
// itself names every pipe and states that nothing was written.
func TestProjectInput_ReadersWithoutAnErrorChannel(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)

	// A healthy tree: the inspection finds nothing.
	if err := refuseNonRegularProjectInputs(root); err != nil {
		t.Fatalf("the inspection must pass over a healthy tree; got %v", err)
	}

	// project.config.json
	restore := projectInputFIFO(t, root, projectConfigRel)
	var answers map[string]string
	var warn bytes.Buffer
	bounded(t, "projectConfigAnswers over a named pipe at the project config", func() {
		answers = projectConfigAnswers(root)
	})
	if len(answers) != 0 {
		t.Errorf("a project config that is not a regular file must read as the absent config; got %v", answers)
	}
	bounded(t, "warnUnresolvedProjectConfigTokens over a named pipe at the project config", func() {
		warn.Reset()
		warnUnresolvedProjectConfigTokens(&warn, root)
	})
	if text := warn.String(); !strings.Contains(text, projectConfigRel+" is a named pipe, not a regular file") || !strings.Contains(text, "Remove or move the entry aside by hand") {
		t.Errorf("the warning must name the entry and the remedy; got:\n%s", text)
	}
	if text := warn.String(); strings.Contains(text, "UNRESOLVED") || strings.Contains(text, "No "+runshape.DirName+"/project.config.json found") {
		t.Errorf("an entry that was not read must not be reported as a missing or unresolved config; got:\n%s", text)
	}
	var ierr error
	bounded(t, "the input inspection over a named pipe at the project config", func() { ierr = refuseNonRegularProjectInputs(root) })
	assertProjectInputRefusal(t, "the input inspection", projectConfigRel, "a named pipe", ierr)
	if !strings.HasPrefix(ierr.Error(), "nothing was written: ") {
		t.Errorf("the inspection must state that nothing was written; got %v", ierr)
	}
	restore()

	// docs-overrides.yml
	restore = projectInputFIFO(t, root, docsOverridesRel)
	var overrides map[string]string
	var derr error
	bounded(t, "readDocsOverrides over a named pipe at the docs overrides", func() {
		overrides, derr = readDocsOverrides(root)
	})
	if overrides != nil {
		t.Errorf("nothing may be returned for an input that was not read; got %v", overrides)
	}
	assertProjectInputRefusal(t, "readDocsOverrides", docsOverridesRel, "a named pipe", derr)
	var out string
	bounded(t, "docs over a named pipe at the docs overrides", func() {
		out, derr = executeCaptureCwd(t, root, []string{"docs", contextDocKeys[0]})
	})
	assertProjectInputRefusal(t, "docs", docsOverridesRel, "a named pipe", derr)
	if strings.Contains(out, "# ") {
		t.Errorf("no doc body may be printed for a refused run; got:\n%s", out)
	}
	restore()

	// AGENTS.core.md: a managed path (the destination preflight covers it on
	// the apply), but doctor's composition check reads it directly.
	src := filepath.Join(root, runshape.DirName, "AGENTS.core.md")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture: no core source at %s (%v); nothing to compose with", src, err)
	}
	if err := os.WriteFile(filepath.Join(root, runshape.DirName, "AGENTS.mission.md"), []byte("# Mission\n"), 0o644); err != nil {
		t.Fatalf("write a mission source: %v", err)
	}
	restore = projectInputFIFO(t, root, agentsCoreRel)
	var body []byte
	var present bool
	var cerr error
	bounded(t, "composeAgentsMdBytes over a named pipe at the core source", func() {
		body, present, cerr = composeAgentsMdBytes(root)
	})
	if body != nil || present {
		t.Errorf("nothing may be composed from an entry that was not read; got %d bytes present=%v", len(body), present)
	}
	assertProjectInputRefusal(t, "composeAgentsMdBytes", agentsCoreRel, "a named pipe", cerr)
	if err := refuseNonRegularProjectInputs(root); err != nil {
		t.Errorf("the managed core source is the destination preflight's to refuse, not the input inspection's; got %v", err)
	}
	restore()
}
