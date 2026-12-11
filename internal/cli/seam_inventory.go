package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/vhqtvn/vh-agent-harness/internal/lineage"
	"github.com/vhqtvn/vh-agent-harness/internal/originhash"
	"github.com/vhqtvn/vh-agent-harness/internal/ownership"
	"github.com/vhqtvn/vh-agent-harness/internal/proposals"
	"github.com/vhqtvn/vh-agent-harness/internal/renderstate"
	"github.com/vhqtvn/vh-agent-harness/internal/substrate"
)

// seamInventory renders the full core corpus + active overlays into a fresh
// out-of-tree staging dir (the EXACT pipeline seamApply and doctor use) and
// resolves the effective ownership class for every staged path. It is the seam
// equivalent of the legacy manifest: the authoritative inventory of every file
// the harness manages, derived LIVE from the embedded corpus + the project's S3
// profile / S2 overrides rather than from a tracked manifest file.
//
// The returned staging dir is the caller's to remove (defer os.RemoveAll). eff
// maps every classified path (core defaults + overlay_extension entries) to its
// resolved class; staged is the sorted list of every rel path the renderer
// actually wrote (a superset of eff for post-render composed files such as
// AGENTS.md). inactive is the set of capability-owned core LIVE paths NOT in
// the resolved selection (capability residue candidates); callers use it to
// exempt prior-version on-disk files from unexpected-drift detection. Callers
// classify a staged path with eff.ClassOf(rel).
//
// eff is the render's OWN ownership map (seamOwnershipDefaults, handed out by
// renderSeamStagingWithRoster: core defaults, the active overlays' paths, the
// generated path when a seat is declared) resolved against the project's
// overrides — the same resolution `update` performs, so diff, preflight,
// accept-platform and uninstall never judge a path by a map of their own.
func seamInventory(target string) (staging string, eff ownership.EffectiveMap, staged []string, inactive map[string]bool, err error) {
	sub, err := coreSubFSImpl()
	if err != nil {
		return "", nil, nil, nil, err
	}
	staging, err = os.MkdirTemp("", "harness-seam-staging-*")
	if err != nil {
		return "", nil, nil, nil, fmt.Errorf("create staging: %w", err)
	}
	// On any error past this point the staging dir is removed so callers never
	// leak it on the failure path (they only defer-clean on success).
	cleanup := func(e error) (string, ownership.EffectiveMap, []string, map[string]bool, error) {
		os.RemoveAll(staging)
		return "", nil, nil, nil, e
	}

	answers := mergeRenderAnswers(installRenderAnswers(target), readProfileAnswers(target))
	r := substrate.EmbedFSRenderer{Source: sub}
	_, _, inactiveLive, _, defaults, rerr := renderSeamStagingWithRoster(staging, r, answers, target, nil)
	if rerr != nil {
		return cleanup(rerr)
	}

	overrides, oerr := readOwnershipOverrides(target)
	if oerr != nil {
		return cleanup(fmt.Errorf("read ownership overrides: %w", oerr))
	}
	eff, rverr := ownership.Resolve(defaults, overrides)
	if rverr != nil {
		return cleanup(fmt.Errorf("ownership resolve (raise-only): %w", rverr))
	}

	for rel := range walkStagedLivePaths(staging) {
		staged = append(staged, rel)
	}
	sort.Strings(staged)
	return staging, eff, staged, inactiveLive, nil
}

// isSeamInstalled reports whether target carries an S1 lineage record (i.e. it
// was installed/updated through the seam). A present-but-unreadable lineage is
// treated as installed (true) so callers surface the seam error rather than
// silently dropping to the legacy manifest path. Absent lineage => false.
func isSeamInstalled(target string) bool {
	lin, err := lineage.Read(target)
	if err != nil {
		return true // leaked/unparseable: belongs to the seam path, let it report
	}
	return lin != nil
}

// liveEntryState is what an inspect-first look at a managed path found. The
// entry is classified by os.Lstat BEFORE anything opens it: an open on a
// named pipe blocks until a writer appears (a socket or a device has its own
// blocking and side-effect modes), so "what is it" is answered first and the
// bytes are read only once the entry is known to be a regular file.
type liveEntryState int

const (
	// liveEntryAbsent: nothing is at the path.
	liveEntryAbsent liveEntryState = iota
	// liveEntryRegular: a regular file, read in full.
	liveEntryRegular
	// liveEntryNotRegular: a symbolic link, a directory, a named pipe, a
	// socket or a device. Never opened; kind() names it. A symbolic link is
	// never followed (its target is not what the path resolves to for the
	// harness's own writer, which refuses to write through one).
	liveEntryNotRegular
	// liveEntryUnreadable: a regular file the read could not complete, or an
	// entry os.Lstat itself could not inspect.
	liveEntryUnreadable
)

// liveEntry is one inspected managed path: the state, the bytes (regular
// only), the Lstat info (every state but absent) and the error behind an
// absent or unreadable state.
type liveEntry struct {
	state liveEntryState
	bytes []byte
	info  os.FileInfo
	err   error
}

// kind names the entry in the words every surface prints: "absent", "a
// regular file", or — for a non-regular entry — what fileKind calls it ("a
// named pipe", "a symbolic link", "a directory", "a socket", "a device", ...).
// An entry that could not even be inspected is never called absent.
func (e liveEntry) kind() string {
	if e.info == nil {
		if e.state == liveEntryAbsent {
			return "absent"
		}
		return "an entry that could not be inspected"
	}
	switch {
	case e.info.Mode().IsRegular():
		return "a regular file"
	case e.info.Mode()&os.ModeDevice != 0:
		return "a device"
	}
	return fileKind(e.info)
}

// readLiveEntry inspects rel under root before anything opens it, and is the
// ONE reader every live managed path goes through — `diff` and the preflight
// drift check (computeSeamDrift), doctor's managed-drift loop, and the
// `accept-platform --stale-only` candidate sweep that computeSeamDrift feeds.
// A non-regular entry is reported by kind and never opened, so none of those
// callers can block on a named pipe, a socket or a device sitting at a
// managed path; each caller decides what the report means for it. Nothing
// here writes, prints, or resolves a path's spelling.
//
// The inspect and the read are two syscalls, so an entry swapped for a pipe
// between them is still opened — the same exposure os.ReadFile always had,
// and one only a concurrent writer in the repo can produce. The guard is for
// the entry as it stands.
func readLiveEntry(root, rel string) liveEntry {
	return readLivePath(filepath.Join(root, filepath.FromSlash(rel)), os.ReadFile)
}

// readLivePath is readLiveEntry on an absolute path, with the read as a
// parameter so a caller that holds its own seam over the bytes (the leaf
// prompt source, readLiveLeafPrompt) inspects the entry by the same rule
// and never through a stat that follows a link. The inspection is always
// os.Lstat and always comes first; `read` runs on a regular file only.
func readLivePath(live string, read func(string) ([]byte, error)) liveEntry {
	info, err := os.Lstat(live)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return liveEntry{state: liveEntryAbsent, err: err}
		}
		return liveEntry{state: liveEntryUnreadable, err: err}
	}
	if !info.Mode().IsRegular() {
		return liveEntry{state: liveEntryNotRegular, info: info}
	}
	b, err := read(live)
	if err != nil {
		return liveEntry{state: liveEntryUnreadable, info: info, err: err}
	}
	return liveEntry{state: liveEntryRegular, bytes: b, info: info}
}

// --- the apply's destination preflight --------------------------------------
//
// The readers above inspect a live path on a REPORTING surface (diff, doctor,
// the drift computation). The apply is the surface that WRITES, and its plan
// observes every live destination through calls that follow a link and open
// what they find (os.Stat, os.ReadFile), then writes with a plain os.WriteFile
// onto the path. So for the apply the inspection has to come before the plan:
// a named pipe at a destination blocks the plan itself until a writer
// appears — no guard placed after it would ever run — and a symbolic link at
// a destination sends the write wherever it points.

// errApplyDestinationRefusal is the sentinel behind every refusal of the
// apply's destination preflight (preflightApplyDestinations).
var errApplyDestinationRefusal = errors.New("a live path this update would write onto or into holds an entry that is not what the write takes")

// applyDestinationRefusal is the preflight's refusal: the sorted problems,
// each naming a path, what sits there, and what the write needed instead.
// postApply counts the problems at a path a step AFTER the managed apply
// writes (postApplyWrites); it is zero when every problem is at a staged
// path, and the refusal then reads exactly as it did before those paths
// were inspected.
type applyDestinationRefusal struct {
	problems  []string
	postApply int
}

func (e *applyDestinationRefusal) Error() string {
	count, it := "1 live path holds", "it"
	if len(e.problems) > 1 {
		count, it = fmt.Sprintf("%d live paths hold", len(e.problems)), "each"
	}
	through := "the plan would read, and the apply would write"
	var tail string
	switch {
	case e.postApply == 0:
		tail = " (where `update` keeps a removed managed path absent as a deletion, `vh-agent-harness accept-platform <path>` puts the platform bytes back)"
	case e.postApply == len(e.problems):
		// Nothing at a managed path is involved: neither the deletion an
		// update keeps nor accept-platform is the remedy. A path a step
		// after the apply writes is written again by the next update.
		through = "a write made after the managed files would go"
		tail = fmt.Sprintf(", which writes %s again", it)
	default:
		through = "the plan would read, and the apply or a step after it would write"
		tail = " (where `update` keeps a removed managed path absent as a deletion, `vh-agent-harness accept-platform <path>` puts the platform bytes back; a path a step after the apply writes is written again)"
	}
	return fmt.Sprintf("%s an entry this update refuses to write onto or into (%s); nothing was written: %s through such an entry (an open on a named pipe blocks until a writer appears; a symbolic link sends the write to whatever it points at). Remove or move %s aside by hand, then re-run `vh-agent-harness update`%s", count, strings.Join(e.problems, "; "), through, it, tail)
}

func (e *applyDestinationRefusal) Unwrap() error { return errApplyDestinationRefusal }

// preflightApplyDestinations inspects, before any plan is built and any
// write is attempted, every live path this apply would write onto or into:
// each path staged for the target (minus the local_only paths, which no
// apply reads or writes), the lineage record and the origin-hash store the
// apply rewrites beside them, every path a step AFTER the managed apply
// writes (postApplyWrites: the always-on context documents, the composed
// AGENTS.md, the proposals ledger, the rendered-outputs manifest), and
// every directory one of them would be written into. An entry that is not
// what the write takes — anything but a regular file or nothing at all
// where a file belongs, anything but a directory or nothing at all where a
// directory belongs: a symbolic link (never followed), a named pipe, a
// socket, a device, a directory in a file's place — refuses the whole
// apply, naming each path and its kind. Nothing is opened to find out: the
// kind comes from os.Lstat alone.
//
// It runs for install, update and the dry-run preview alike — every apply
// passes through seamApply — so the preview is the refusal the live run
// gives. The managed write itself is unchanged (a plain write onto the
// path): an entry swapped in AFTER this inspection is still written
// through. That window is documented in README.agent.md as a known limit;
// this preflight closes the standing entry, not the race. The post-apply
// writers close it on their own side (writePostApply).
func preflightApplyDestinations(target, staging string, cls *substrate.Classifier) error {
	rels, err := applyDestinations(target, staging, cls)
	if err != nil {
		return err
	}
	writes, err := postApplyWrites(target)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	checked := map[string]bool{}
	var problems []string
	postApply := 0
	note := func(problem string, after bool) {
		if !seen[problem] {
			seen[problem] = true
			problems = append(problems, problem)
			if after {
				postApply++
			}
		}
	}
	// inspect checks rel and every directory it would be written into, up to
	// the target root. what is "" for a staged path and names the write for
	// a path a step after the apply writes. A directory checked once was
	// checked together with all of its own ancestors.
	inspect := func(rel, what string) {
		after := what != ""
		if problem := destinationProblemFor(target, rel, false, what); problem != "" {
			note(problem, after)
		}
		for dir := path.Dir(rel); dir != "." && dir != "/" && dir != ""; dir = path.Dir(dir) {
			if checked[dir] {
				break
			}
			checked[dir] = true
			if problem := destinationProblemFor(target, dir, true, what); problem != "" {
				note(problem, after)
			}
		}
	}
	for _, rel := range rels {
		inspect(rel, "")
	}
	for _, write := range writes {
		inspect(write.rel, write.what)
	}
	if len(problems) == 0 {
		return nil
	}
	sort.Strings(problems)
	return &applyDestinationRefusal{problems: problems, postApply: postApply}
}

// applyDestinations lists the live paths the apply writes: every path staged
// for the target that is not local_only, and the lineage record and the
// origin-hash store. The walk of staging is strict — a destination the walk
// cannot list is reported, never skipped, since a skipped destination is one
// the apply could write uninspected.
func applyDestinations(target, staging string, cls *substrate.Classifier) ([]string, error) {
	var rels []string
	err := filepath.WalkDir(staging, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(staging, p)
		if rerr != nil {
			return rerr
		}
		rel = filepath.ToSlash(rel)
		if cls != nil {
			if c, ok := cls.Classify(rel); ok && c.Class == ownership.ClassLocalOnly {
				return nil
			}
		}
		rels = append(rels, rel)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list the staged destinations: %w", err)
	}
	for _, filePath := range []func(string) string{lineage.FilePath, originhash.FilePath} {
		rel, rerr := filepath.Rel(target, filePath(target))
		if rerr != nil {
			return nil, rerr
		}
		rels = append(rels, filepath.ToSlash(rel))
	}
	sort.Strings(rels)
	return rels, nil
}

// destinationProblem inspects rel under target with os.Lstat and returns the
// preflight's problem with it, or "" when the entry is what the apply takes:
// a regular file, or nothing at all, where a file belongs (wantDir false); a
// directory, or nothing at all, where a directory belongs (wantDir true). An
// entry that cannot be inspected at all is a problem too — never "absent" —
// with one exception: "not a directory" means an ANCESTOR of the path is not
// a directory, and that ancestor is reported by its own inspection (every
// directory up to the target root is checked), so the path itself says
// nothing — one problem, not one per file beneath it.
func destinationProblem(target, rel string, wantDir bool) string {
	return destinationProblemFor(target, rel, wantDir, "")
}

// destinationProblemFor is destinationProblem for a path a step after the
// managed apply writes: what names that write, and the problem says it would
// have gone onto or into the entry. With what empty the problem is the
// staged path's own wording, unchanged.
func destinationProblemFor(target, rel string, wantDir bool, what string) string {
	info, err := os.Lstat(filepath.Join(target, filepath.FromSlash(rel)))
	switch {
	case err == nil:
		kind := liveEntry{state: liveEntryNotRegular, info: info}.kind()
		if wantDir {
			if info.IsDir() {
				return ""
			}
			if what == "" {
				return fmt.Sprintf("%s is %s, not a directory (a managed file would be written into it)", rel, kind)
			}
			return fmt.Sprintf("%s is %s, not a directory (%s would be written into it)", rel, kind, what)
		}
		if info.Mode().IsRegular() {
			return ""
		}
		if what == "" {
			return fmt.Sprintf("%s is %s, not a regular file", rel, kind)
		}
		return fmt.Sprintf("%s is %s, not a regular file (%s would be written onto it)", rel, kind, what)
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return ""
	default:
		return fmt.Sprintf("%s could not be inspected (%v)", rel, err)
	}
}

// --- the paths a step after the managed apply writes -------------------------
//
// The staged walk never sees the paths the apply writes AFTER the managed
// files have landed. Their writers used the same plain writes (os.MkdirAll,
// os.WriteFile, an append-only open), so a symbolic link standing at one of
// them — or at a directory on the way to one — sent the write wherever it
// pointed, with no concurrent substitution involved. They are held to the
// one rule in two lines: the preflight above inspects them with everything
// else before any write, and each writer itself refuses to write onto or
// through anything but a regular file (writePostApply).

// applyWrite is one live path a step after the managed apply writes: the
// repository-relative path, and what the step writes there, in the words the
// refusal names.
type applyWrite struct {
	rel  string
	what string
}

// postApplyWrites lists every live path the apply writes after the managed
// files have landed. Each is written on a live apply, so each must be absent
// or a regular file before the run:
//
//   - the always-on context documents (materializeContextDocs);
//   - the composed root AGENTS.md, exactly when the composer will write it
//     (agentsMdWillBeComposed);
//   - the proposals ledger (proposals.Append opens it append-only through
//     whatever sits at the path);
//   - the rendered-outputs manifest (its rename replaces the entry itself).
//
// The run-shape seed and the agent-model selectors are deliberately absent:
// each is written only where NOTHING is, and existence is decided by
// os.Lstat there, so an entry at one of them — a link included — is present
// and is left alone, not refused.
func postApplyWrites(target string) ([]applyWrite, error) {
	writes := make([]applyWrite, 0, len(contextDocKeys)+3)
	for _, key := range contextDocKeys {
		writes = append(writes, applyWrite{rel: contextDocRel(key), what: "an always-on context document"})
	}
	if agentsMdWillBeComposed(target) {
		writes = append(writes, applyWrite{rel: composedAgentsRel, what: "the composed AGENTS.md"})
	}
	for _, record := range []struct {
		filePath func(string) string
		what     string
	}{
		{proposals.FilePath, "the proposal ledger"},
		{renderstate.FilePath, "the rendered-outputs manifest"},
	} {
		rel, err := filepath.Rel(target, record.filePath(target))
		if err != nil {
			return nil, err
		}
		writes = append(writes, applyWrite{rel: filepath.ToSlash(rel), what: record.what})
	}
	sort.Slice(writes, func(i, j int) bool { return writes[i].rel < writes[j].rel })
	return writes, nil
}

// agentsMdWillBeComposed reports whether composeAgentsMd will write the root
// AGENTS.md for target: exactly when the mission source resolves to a
// regular file, which is when composeAgentsMdBytes finds it present
// (readProjectInput). Decided by os.Lstat, and by os.Stat for a link (which
// resolves the chain and opens nothing): the same two inspections the
// composer's reader makes, so the preflight never refuses a path the
// composer would not write, nor passes one it would.
//
// It is the ONE predicate three consumers share, and they must not diverge:
// the destination preflight (which entry it refuses), the composer's write
// (whether AGENTS.md is written), and the update path's accounting
// (updatePostApplyPaths — whether the fleet tracks the composed file). A
// tracking consumer judging by a stricter rule than the writer (Lstat-regular
// only) put the recomposed AGENTS.md of a symlinked mission source outside
// the tracked set, where a change confined to it read as unchanged.
func agentsMdWillBeComposed(target string) bool {
	live := filepath.Join(target, filepath.FromSlash(agentsMissionRel))
	info, err := os.Lstat(live)
	switch {
	case err != nil:
		return false
	case info.Mode().IsRegular():
		return true
	case info.Mode()&os.ModeSymlink != 0:
		resolved, serr := os.Stat(live)
		return serr == nil && resolved.Mode().IsRegular()
	}
	return false
}

// nonRegularWriteError reports a post-apply write that refused the entry at
// its live path: the path, the kind of entry, what the write needed instead,
// and the remedy. Nothing was written there. It carries the no-follow
// writer's sentinel (errAcceptNonRegularEntry), so a caller that classifies
// by it sees the same refusal wherever the write came from.
type nonRegularWriteError struct {
	rel  string
	kind string
	want string
}

func (e *nonRegularWriteError) Error() string {
	return fmt.Sprintf("%s is %s, not %s; nothing was written there: the harness never writes onto or through such an entry. Remove or move it aside by hand, then re-run `vh-agent-harness update`, which writes it again", e.rel, e.kind, e.want)
}

func (e *nonRegularWriteError) Unwrap() error { return errAcceptNonRegularEntry }

// writePostApply is the ONE write the steps after the managed apply
// perform: it writes data to rel under target through the shared no-follow
// writer (writeAcceptLiveNoFollow — the seam accept-platform's live write
// goes through), so a symbolic link at the final component is refused and
// never truncated onto, on every platform. The entry is inspected first
// (os.Lstat; nothing is opened): anything but a regular file or nothing at
// all is refused by kind, so a directory, a named pipe or a socket at the
// path is never opened either. The directory rel sits in must already exist
// and be a real directory (ensureRealDir). A non-regular entry is reported
// with the remedy (nonRegularWriteError); any other failure is the write's
// own error, wrapped with the path.
func writePostApply(target, rel string, data []byte) error {
	live := filepath.Join(target, filepath.FromSlash(rel))
	if info, err := os.Lstat(live); err == nil {
		if !info.Mode().IsRegular() {
			kind := liveEntry{state: liveEntryNotRegular, info: info}.kind()
			return &nonRegularWriteError{rel: rel, kind: kind, want: "a regular file"}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("inspect %s before writing it: %w", rel, err)
	}
	if err := writeAcceptLiveNoFollow(live, data, 0o644); err != nil {
		if errors.Is(err, errAcceptNonRegularEntry) {
			// The entry changed between the inspection above and the write.
			kind := "an entry that could not be inspected"
			// Named by kind only while it still is not a regular file: an
			// entry swapped BACK meanwhile is not misnamed "a regular file,
			// not a regular file".
			if info, ierr := os.Lstat(live); ierr == nil && !info.Mode().IsRegular() {
				kind = liveEntry{state: liveEntryNotRegular, info: info}.kind()
			}
			return &nonRegularWriteError{rel: rel, kind: kind, want: "a regular file"}
		}
		return fmt.Errorf("write %s: %w", rel, err)
	}
	return nil
}

// ensureRealDir makes the directory rel under root, creating the components
// that are absent, and refuses a component that is present and is not a real
// directory — a symbolic link to a directory included, since a file written
// beneath it would land wherever the link points. The refusal names the
// component that is wrong, with the remedy (nonRegularWriteError). Each
// component is created with os.Mkdir only after os.Lstat found nothing
// there, so a link swapped in on the way makes the Mkdir fail rather than be
// followed. Nothing is opened.
func ensureRealDir(root, rel string) error {
	if rel == "" || rel == "." {
		return nil
	}
	live, soFar := root, ""
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		live = filepath.Join(live, part)
		soFar = path.Join(soFar, part)
		info, err := os.Lstat(live)
		switch {
		case err == nil:
			if !info.IsDir() {
				kind := liveEntry{state: liveEntryNotRegular, info: info}.kind()
				return &nonRegularWriteError{rel: soFar, kind: kind, want: "a directory"}
			}
		case errors.Is(err, fs.ErrNotExist):
			if err := os.Mkdir(live, 0o755); err != nil {
				return fmt.Errorf("create the directory %s: %w", soFar, err)
			}
		default:
			return fmt.Errorf("inspect the directory %s: %w", soFar, err)
		}
	}
	return nil
}
