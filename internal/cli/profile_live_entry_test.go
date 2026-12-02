package cli

// The live profile (vh-harness-profile.yml) is an INPUT to every render, to
// doctor and to `diff`, and every reader of it used to open it with
// os.ReadFile — which opens first. A named pipe at the path therefore blocked
// `update`, `update --dry-run`, `doctor`, `diff` and `accept-platform` until a
// writer appeared, before any guard ran. The profile is now inspected
// (os.Lstat) before anything opens it and only a regular file is read, by the
// rule every managed path already follows (readLiveEntry). These tests pin:
//
//   - the refusal is typed and names the path, the kind and the remedy;
//   - the five commands return promptly with it (under bounded(), so a
//     regression is a failed timeout, not a hung run);
//   - a control with a regular profile behaves as before;
//   - the lenient readers, which have no error channel, never block either.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
)

// profileCommandRun is one command run against a fixture: its captured stdout
// and stderr, and the command's error.
type profileCommandRun struct {
	name   string
	stdout string
	stderr string
	err    error
}

// profileDoctorRun runs doctor against root and returns stdout with the
// command's error (seamDoctorOut keeps the output only).
func profileDoctorRun(t *testing.T, root string) (string, error) {
	t.Helper()
	var out string
	var err error
	runWithCwd(t, root, func() {
		doctorTargetFlag = root
		defer func() { doctorTargetFlag = "" }()
		cmd, buf := newOutCmd()
		err = runDoctor(cmd, []string{})
		out = buf.String()
	})
	return out, err
}

// profileCommandRuns runs the five commands that read the profile on their
// ordinary path — update, update --dry-run, doctor, diff and
// accept-platform --all --dry-run — against root, EACH under bounded(): a
// command that opened the profile instead of inspecting it would block until
// a writer appeared, and the timeout turns that into a failure. os.Stderr is
// captured so the warnings the commands emit there stay out of the test log;
// a genuine runtime error goes to the command's own error stream instead
// (reportRunErrToStderr), which the harness buffers, so it is asserted
// through the returned error.
func profileCommandRuns(t *testing.T, root string) []profileCommandRun {
	t.Helper()
	runs := []struct {
		name string
		run  func() (string, error)
	}{
		{"update", func() (string, error) { return seamUpdateOut(t, root) }},
		{"update --dry-run", func() (string, error) {
			withDryRun(t, true)
			defer withDryRun(t, false)
			return seamUpdateOut(t, root)
		}},
		{"doctor", func() (string, error) { return profileDoctorRun(t, root) }},
		{"diff", func() (string, error) { return seamDiffOut(t, root) }},
		{"accept-platform --all --dry-run", func() (string, error) {
			return seamAcceptPlatformBatch(t, root, true, false, true)
		}},
	}
	out := make([]profileCommandRun, 0, len(runs))
	for _, r := range runs {
		run := profileCommandRun{name: r.name}
		bounded(t, r.name+" over the harness profile", func() {
			run.stderr = captureStderr(t, func() { run.stdout, run.err = r.run() })
		})
		out = append(out, run)
	}
	return out
}

// assertProfileRefusal pins that err is the typed refusal for an entry of the
// given kind at the profile path: it carries the sentinel, and its text names
// the path, the kind and the one remedy.
func assertProfileRefusal(t *testing.T, what, kind string, err error) {
	t.Helper()
	if err == nil {
		t.Errorf("%s must refuse an entry that is %s at the profile path", what, kind)
		return
	}
	if !errors.Is(err, errNonRegularProfile) {
		t.Errorf("%s: the refusal must carry errNonRegularProfile; got %v", what, err)
	}
	var typed *nonRegularProfileError
	if !errors.As(err, &typed) {
		t.Errorf("%s: the refusal must be a *nonRegularProfileError; got %T", what, err)
	}
	for _, want := range []string{
		harnessProfileName + " is " + kind + ", not a regular file",
		"Remove or move the entry aside by hand",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%s: the refusal must state %q; got %v", what, want, err)
		}
	}
}

// TestProfile_InspectedBeforeOpened_RefusalIsTyped pins the reader itself at
// the profile path: what sits there is decided by os.Lstat, a regular file is
// the only entry read, and every other entry — a directory, a symbolic link
// (never followed, whatever it points at), a named pipe — is the typed
// refusal naming the path and the kind. Nothing and a regular file are not a
// refusal. The link and the pipe are read under bounded().
func TestProfile_InspectedBeforeOpened_RefusalIsTyped(t *testing.T) {
	root := t.TempDir()
	path := profilePath(root)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create the profile directory: %v", err)
	}
	const body = "profile: supervised\n"

	// Nothing at the path: absent, no refusal.
	if e := readLiveProfile(root); e.state != liveEntryAbsent {
		t.Errorf("nothing at the path must read as absent; got state %v", e.state)
	}
	if err := profileRefusal(readLiveProfile(root)); err != nil {
		t.Errorf("nothing at the path is not a refusal; got %v", err)
	}

	// A regular file: read, no refusal.
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write a regular profile: %v", err)
	}
	if e := readLiveProfile(root); e.state != liveEntryRegular || string(e.bytes) != body {
		t.Errorf("a regular file must be read; got state %v bytes %q", e.state, e.bytes)
	}
	if err := profileRefusal(readLiveProfile(root)); err != nil {
		t.Errorf("a regular file is not a refusal; got %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove the regular profile: %v", err)
	}

	// A directory where the file belongs.
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatalf("plant a directory at the profile path: %v", err)
	}
	assertProfileRefusal(t, "a directory at the profile path", "a directory", profileRefusal(readLiveProfile(root)))
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove the directory: %v", err)
	}

	// A symbolic link to a regular file elsewhere: refused as the link and
	// never followed — the harness's rule for a managed path. The target is
	// left as it was.
	elsewhere := filepath.Join(t.TempDir(), "elsewhere.yml")
	if err := os.WriteFile(elsewhere, []byte(body), 0o644); err != nil {
		t.Fatalf("write the link target: %v", err)
	}
	symlinkOrSkip(t, elsewhere, path)
	var linkErr error
	bounded(t, "the profile reader over a symbolic link at the profile path", func() {
		linkErr = profileRefusal(readLiveProfile(root))
	})
	assertProfileRefusal(t, "a symbolic link at the profile path", "a symbolic link", linkErr)
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove the symbolic link: %v", err)
	}
	if b, rerr := os.ReadFile(elsewhere); rerr != nil || string(b) != body {
		t.Errorf("the link target must be left as it was; err=%v bytes %q", rerr, b)
	}

	// A named pipe: never opened, so the reader returns.
	mkfifo(t, path)
	var pipeErr error
	bounded(t, "the profile reader over a named pipe at the profile path", func() {
		pipeErr = profileRefusal(readLiveProfile(root))
	})
	assertProfileRefusal(t, "a named pipe at the profile path", "a named pipe", pipeErr)
}

// TestProfile_NonRegularEntry_CommandsReturnPromptly is the command-level
// proof, with its own control. On a fresh seam install (a REGULAR profile)
// the five commands behave as before: update and its preview succeed, doctor
// is HEALTHY, diff reports no problem it did not already have and never a
// runtime error, and the accept-platform preview succeeds. With the profile
// replaced by a named pipe, each returns promptly (bounded()) with the typed
// refusal, and nothing is written: the tree digest — the pipe included, by
// mode — is byte-identical across the five refusals.
func TestProfile_NonRegularEntry_CommandsReturnPromptly(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)
	path := profilePath(root)

	// --- control: a regular profile behaves as before ------------------------
	control := profileCommandRuns(t, root)
	for _, run := range control {
		switch run.name {
		case "diff":
			// diff exits through errSilent when it reports drift; what it
			// must never do is fail as a runtime error or name the profile.
			var silent errSilent
			if run.err != nil && !errors.As(run.err, &silent) {
				t.Errorf("control: diff must not fail as a runtime error; got %v", run.err)
			}
			for _, stream := range []string{run.stdout, run.stderr} {
				if strings.Contains(stream, harnessProfileName+" is ") {
					t.Errorf("control: diff must not report the regular profile; stream:\n%s", stream)
				}
			}
		case "doctor":
			if run.err != nil || !strings.Contains(run.stdout, "result: HEALTHY") {
				t.Errorf("control: doctor must be HEALTHY over a regular profile; err=%v out:\n%s", run.err, run.stdout)
			}
		default:
			if run.err != nil {
				t.Errorf("control: %s must succeed over a regular profile; got %v (stderr:\n%s)", run.name, run.err, run.stderr)
			}
		}
	}

	// --- a named pipe where the profile belongs ------------------------------
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove the regular profile: %v", err)
	}
	mkfifo(t, path)
	before := harnessTreeDigest(t, root)

	refused := profileCommandRuns(t, root)
	if len(refused) != len(control) {
		t.Fatalf("fixture: the same five commands must run in both phases; got %d and %d", len(control), len(refused))
	}
	for _, run := range refused {
		// The refusal is the command's error — what main() reports on stderr
		// (reportRunErrToStderr writes to the command's error stream, which
		// the test harness buffers).
		assertProfileRefusal(t, run.name, "a named pipe", run.err)
	}

	// Nothing was written: the entry is still the pipe, and the two trees —
	// the lineage record and the origin-hash store among them — are unchanged.
	if info, lerr := os.Lstat(path); lerr != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Errorf("the named pipe must be left as planted; err=%v mode=%v", lerr, info)
	}
	if got := harnessTreeDigest(t, root); got != before {
		t.Errorf("a refusal must write nothing; the harness trees' digest was %s and is now %s", before, got)
	}
}

// TestProfile_NonRegularEntry_LenientReadersNeverBlock pins the reader tier
// that has no error channel: the best-effort readers and the discovery
// surfaces treat an entry that is not a regular file exactly as they treat an
// unreadable profile — their documented fallback, never a block. Each call
// runs under bounded().
func TestProfile_NonRegularEntry_LenientReadersNeverBlock(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)
	path := profilePath(root)
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove the regular profile: %v", err)
	}
	mkfifo(t, path)

	var (
		answers   map[string]string
		overlays  []string
		features  map[string]bool
		selection []resolver.CapabilityID
		modules   []string
		packSet   []string
		packSetOK bool
	)
	bounded(t, "the lenient profile readers over a named pipe", func() {
		answers = readProfileAnswers(root)
		overlays = activeOverlays(root)
		features = reconciledFeatures(root)
		selection = readProfileSelection(root)
		modules = liveProfileModules(root)
		packSet, packSetOK = renderPackSet(root)
	})
	if got := corpusDefaultProfileAnswers(); len(answers) != len(got) {
		t.Errorf("readProfileAnswers must fall back to the corpus default answers; got %v want %v", answers, got)
	}
	if overlays != nil {
		t.Errorf("activeOverlays must read as no overlays; got %v", overlays)
	}
	if got := corpusDefaultFeatures(); len(features) != len(got) {
		t.Errorf("reconciledFeatures must fall back to the platform default; got %v want %v", features, got)
	}
	if got := corpusDefaultProfileSelection(); len(selection) != len(got) {
		t.Errorf("readProfileSelection must fall back to the corpus default selection; got %v want %v", selection, got)
	}
	if modules != nil {
		t.Errorf("liveProfileModules must read as none; got %v", modules)
	}
	if packSetOK {
		t.Errorf("renderPackSet must report !ok (its callers fall back to the legacy signals); got %v", packSet)
	}

	// The roster's own profile readers take the same path: the mode reader
	// returns the typed refusal, the defect reader yields nothing.
	var (
		mode    resolver.RosterMode
		modeSet bool
		modeErr error
		defects int
	)
	bounded(t, "the roster profile readers over a named pipe", func() {
		mode, modeSet, modeErr = readReviewRosterModeWithBootstrap(root, nil)
		_, ds := profileDefectsOutsideRoster(root, nil)
		defects = len(ds)
	})
	assertProfileRefusal(t, "readReviewRosterModeWithBootstrap over a named pipe", "a named pipe", modeErr)
	if modeSet || mode != "" || defects != 0 {
		t.Errorf("no roster fact may be read from a named pipe; mode=%q set=%v defects=%d", mode, modeSet, defects)
	}
}
