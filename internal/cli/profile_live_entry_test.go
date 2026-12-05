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
	"syscall"
	"testing"
	"time"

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

// ── `install` over a profile entry that is not a regular file ───────────────
//
// The pins above cover the commands whose profile readers are strict. `install`
// is not one of them: its bootstrap read (resolveInstallBootstrap) and — with
// no selector — its selection print still open the profile with an ordinary
// os.ReadFile, ahead of the apply's strict reader. README.agent.md lists that
// among its known limits ("`install` … read the profile with an ordinary
// read"), and so does the reader comment in profile.go. The tests below
// characterize what that means today, per entry kind, so the limit is a pinned
// fact and not only a sentence:
//
//   - a named pipe blocks `install` — the read comes first, before any flag
//     matters — and once a writer releases the reader the command ends in the
//     apply's typed refusal, having written nothing;
//   - a directory fails closed as install's own usage error ("cannot read live
//     profile"): an existing install is never taken for a greenfield target;
//   - a symbolic link is followed to decide whether a live profile exists, and
//     the refusal comes from the apply's strict reader only after that.
//
// Nothing here is a recommendation. A change that makes `install` inspect the
// entry first (the fix) must update these pins, the reader comment in
// profile.go and the README's known-limit sentence together.

// profileInstallForm is one form of `install` the characterization runs.
type profileInstallForm struct {
	name   string
	dryRun bool
	full   bool
}

// profileInstallForms are the forms every entry kind is run in: the bare verb
// and its preview.
var profileInstallForms = []profileInstallForm{
	{name: "install"},
	{name: "install --dry-run", dryRun: true},
}

// profileInstallRun runs `install` (runInstall, the verb's own path) against
// root in the given form and returns what it printed and returned.
func profileInstallRun(t *testing.T, root string, form profileInstallForm) profileCommandRun {
	t.Helper()
	installFl = newInstallFlags()
	installFl.target = root
	installFl.dryRun = form.dryRun
	installFl.full = form.full
	cmd, buf := newOutCmd()
	run := profileCommandRun{name: form.name}
	run.stderr = captureStderr(t, func() { run.err = runInstall(cmd, []string{}) })
	run.stdout = buf.String()
	return run
}

// assertInstallUsageRefusal pins install's own fail-closed failure over a
// profile it cannot read: the command says it cannot read the live profile,
// naming the path. It is install's usage error, not the typed refusal — the
// apply's strict reader is never reached.
func assertInstallUsageRefusal(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil {
		t.Errorf("%s must fail closed over a profile it cannot read", what)
		return
	}
	for _, want := range []string{"install: cannot read live profile", harnessProfileName} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%s: the failure must state %q; got %v", what, want, err)
		}
	}
	if errors.Is(err, errNonRegularProfile) {
		t.Errorf("%s: the failure is install's usage error, not the typed refusal; got %v", what, err)
	}
}

// assertInstallWroteNothing pins what every refusing run shares: the entry at
// the profile path is still the planted kind, and the harness trees' digest is
// unchanged.
func assertInstallWroteNothing(t *testing.T, root, before string, kind os.FileMode, what string) {
	t.Helper()
	if info, lerr := os.Lstat(profilePath(root)); lerr != nil || info.Mode()&kind == 0 {
		t.Errorf("%s: the planted entry must be left as it was; err=%v mode=%v", what, lerr, info)
	}
	if got := harnessTreeDigest(t, root); got != before {
		t.Errorf("%s: a refusal must write nothing; the harness trees' digest was %s and is now %s", what, before, got)
	}
}

// TestProfile_NonRegularEntry_InstallCharacterization runs the verb and its
// preview over a directory and over a symbolic link (to a regular profile,
// and dangling), on an existing install and on a greenfield target. Every run
// is under bounded(): these forms return promptly today, so a hang here would
// be a regression (only the named pipe is known to block — next test).
func TestProfile_NonRegularEntry_InstallCharacterization(t *testing.T) {
	// installed returns a scratch repository with a seam install — a REGULAR
	// profile — and hands the profile path to plant, which replaces it.
	installed := func(t *testing.T, plant func(t *testing.T, path string)) (root, before string) {
		t.Helper()
		root = t.TempDir()
		seamInstallInto(t, root)
		plant(t, profilePath(root))
		return root, harnessTreeDigest(t, root)
	}
	// greenfield returns a target with no harness at all — only the directory
	// the profile belongs in — and hands the profile path to plant.
	greenfield := func(t *testing.T, plant func(t *testing.T, path string)) (root, before string) {
		t.Helper()
		root = t.TempDir()
		path := profilePath(root)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("create the profile directory: %v", err)
		}
		plant(t, path)
		return root, harnessTreeDigest(t, root)
	}
	asDirectory := func(t *testing.T, path string) {
		t.Helper()
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatalf("plant a directory at the profile path: %v", err)
		}
	}
	removeProfile := func(t *testing.T, path string) {
		t.Helper()
		if err := os.Remove(path); err != nil {
			t.Fatalf("remove the regular profile: %v", err)
		}
	}
	danglingLink := func(t *testing.T, path string) {
		t.Helper()
		symlinkOrSkip(t, filepath.Join(t.TempDir(), "profile-that-is-not-there.yml"), path)
	}
	// runs both forms over the planted entry, checks each run and pins that
	// neither wrote anything.
	runs := func(t *testing.T, root, before, entry string, kind os.FileMode, check func(t *testing.T, run profileCommandRun)) {
		t.Helper()
		for _, form := range profileInstallForms {
			var run profileCommandRun
			bounded(t, form.name+" over "+entry+" at the profile path", func() { run = profileInstallRun(t, root, form) })
			check(t, run)
			assertInstallWroteNothing(t, root, before, kind, form.name)
		}
	}
	usage := func(t *testing.T, run profileCommandRun) {
		t.Helper()
		assertInstallUsageRefusal(t, run.name, run.err)
	}
	refusedAsLink := func(t *testing.T, run profileCommandRun) {
		t.Helper()
		assertProfileRefusal(t, run.name, "a symbolic link", run.err)
	}

	t.Run("a directory over an existing install", func(t *testing.T) {
		root, before := installed(t, func(t *testing.T, path string) {
			removeProfile(t, path)
			asDirectory(t, path)
		})
		runs(t, root, before, "a directory", os.ModeDir, usage)
	})

	t.Run("a directory on a greenfield target", func(t *testing.T) {
		root, before := greenfield(t, asDirectory)
		// An entry install cannot read is never taken for "no profile": the
		// greenfield default is not seeded over it.
		runs(t, root, before, "a directory", os.ModeDir, usage)
	})

	t.Run("a symbolic link to a regular profile over an existing install", func(t *testing.T) {
		var target, moved string
		root, before := installed(t, func(t *testing.T, path string) {
			// The regular profile moves out of the harness tree; a link to
			// it takes its place.
			target = filepath.Join(t.TempDir(), "profile-moved-aside.yml")
			if err := os.Rename(path, target); err != nil {
				t.Fatalf("move the regular profile aside: %v", err)
			}
			b, err := os.ReadFile(target)
			if err != nil {
				t.Fatalf("read the moved profile: %v", err)
			}
			moved = string(b)
			symlinkOrSkip(t, target, path)
		})
		runs(t, root, before, "a symbolic link", os.ModeSymlink, func(t *testing.T, run profileCommandRun) {
			// install reads THROUGH the link: its report names the live
			// profile it found there ...
			if want := "selection (source: existing live profile (preserved))"; !strings.Contains(run.stdout, want) {
				t.Errorf("%s: install reads through a link to a regular profile to decide a live profile exists; its report must carry %q; stdout:\n%s", run.name, want, run.stdout)
			}
			// ... and only the apply's strict reader refuses it.
			refusedAsLink(t, run)
		})
		// A selector is refused the other way round: to install the link
		// reads as a live profile that already exists.
		var sel profileCommandRun
		bounded(t, "install --full over a symbolic link at the profile path", func() {
			sel = profileInstallRun(t, root, profileInstallForm{name: "install --full", full: true})
		})
		if sel.err == nil || !strings.Contains(sel.err.Error(), "selector --full refused: a live profile already exists") {
			t.Errorf("install --full must refuse a selector against a linked live profile as it would against a real one; got %v", sel.err)
		}
		assertInstallWroteNothing(t, root, before, os.ModeSymlink, sel.name)
		if b, rerr := os.ReadFile(target); rerr != nil || string(b) != moved {
			t.Errorf("the link target must be left as it was; err=%v", rerr)
		}
	})

	t.Run("a dangling symbolic link over an existing install", func(t *testing.T) {
		root, before := installed(t, func(t *testing.T, path string) {
			removeProfile(t, path)
			danglingLink(t, path)
		})
		runs(t, root, before, "a symbolic link", os.ModeSymlink, func(t *testing.T, run profileCommandRun) {
			// The ordinary read cannot follow the link, reads that as "no
			// live profile" and picks the greenfield default ...
			if want := "selection (source: greenfield default"; !strings.Contains(run.stdout, want) {
				t.Errorf("%s: a dangling link reads to install as no live profile, so the greenfield default is picked; its report must carry %q; stdout:\n%s", run.name, want, run.stdout)
			}
			// ... and the apply's strict reader then refuses the link.
			refusedAsLink(t, run)
		})
	})

	t.Run("a dangling symbolic link on a greenfield target", func(t *testing.T) {
		root, before := greenfield(t, danglingLink)
		runs(t, root, before, "a symbolic link", os.ModeSymlink, refusedAsLink)
	})
}

// installBlockWindow is how long the named-pipe pin waits before calling
// `install` blocked. A form that is going to refuse over a directory or a
// link returns in well under a second.
const installBlockWindow = 3 * time.Second

// releasePipeReader unblocks a reader sitting in open() on the named pipe at
// path: a writer opens the pipe without blocking — possible exactly while a
// reader has it open — and closes again, which hands that reader an end of
// file. It reports whether there was a reader to release.
func releasePipeReader(path string) bool {
	fd, err := syscall.Open(path, syscall.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	return syscall.Close(fd) == nil
}

// TestProfile_NonRegularEntry_InstallBlocksOnNamedPipe pins the known limit
// itself. `install` opens the profile with an ordinary read before anything
// else, so a named pipe there blocks the verb — the bare form, every selector
// and the preview alike, since the read comes before any flag is consulted.
// The pin waits a window and requires the command NOT to have returned; it
// then releases the blocked reader and requires the command to end the way the
// other non-regular entries do — in the apply's typed refusal, having written
// nothing — so nothing is left blocked behind the test.
func TestProfile_NonRegularEntry_InstallBlocksOnNamedPipe(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)
	path := profilePath(root)
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove the regular profile: %v", err)
	}
	mkfifo(t, path)
	before := harnessTreeDigest(t, root)

	// `install` runs in its own goroutine: the pin is that it does not
	// return, which bounded() cannot express.
	type outcome struct {
		stdout string
		stderr string
		err    error
	}
	installFl = newInstallFlags()
	installFl.target = root
	cmd, buf := newOutCmd()
	done := make(chan outcome, 1)
	go func() {
		var oc outcome
		oc.stderr = captureStderr(t, func() { oc.err = runInstall(cmd, []string{}) })
		oc.stdout = buf.String()
		done <- oc
	}()

	select {
	case oc := <-done:
		t.Fatalf("install returned within %s over a named pipe at the profile path (err=%v, stdout:\n%s): it no longer opens the profile with an ordinary read. Update this pin, the reader comment in profile.go and README.agent.md's known-limit sentence together", installBlockWindow, oc.err, oc.stdout)
	case <-time.After(installBlockWindow):
	}

	// Release the blocked reader — install reads the profile twice on this
	// path (its bootstrap read, then its selection print) — and collect how
	// the command then ends.
	var oc outcome
	expired := time.After(liveEntryTimeout)
collect:
	for {
		releasePipeReader(path)
		select {
		case oc = <-done:
			break collect
		case <-time.After(50 * time.Millisecond):
		}
		select {
		case <-expired:
			t.Fatalf("install did not return within %s after its reader was released", liveEntryTimeout)
		default:
		}
	}
	assertProfileRefusal(t, "install, once its reader was released", "a named pipe", oc.err)
	assertInstallWroteNothing(t, root, before, os.ModeNamedPipe, "install")
}
