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
type applyDestinationRefusal struct {
	problems []string
}

func (e *applyDestinationRefusal) Error() string {
	count, it := "1 live path holds", "it"
	if len(e.problems) > 1 {
		count, it = fmt.Sprintf("%d live paths hold", len(e.problems)), "each"
	}
	return fmt.Sprintf("%s an entry this update refuses to write onto or into (%s); nothing was written: the plan would read, and the apply would write, through such an entry (an open on a named pipe blocks until a writer appears; a symbolic link sends the write to whatever it points at). Remove or move %s aside by hand, then re-run `vh-agent-harness update` (where `update` keeps a removed managed path absent as a deletion, `vh-agent-harness accept-platform <path>` puts the platform bytes back)", count, strings.Join(e.problems, "; "), it)
}

func (e *applyDestinationRefusal) Unwrap() error { return errApplyDestinationRefusal }

// preflightApplyDestinations inspects, before any plan is built and any
// write is attempted, every live path this apply would write onto or into:
// each path staged for the target (minus the local_only paths, which no
// apply reads or writes), the lineage record and the origin-hash store the
// apply rewrites beside them, and every directory a staged file would be
// written into. An entry that is not what the write takes — anything but a
// regular file or nothing at all where a file belongs, anything but a
// directory or nothing at all where a directory belongs: a symbolic link
// (never followed), a named pipe, a socket, a device, a directory in a
// file's place — refuses the whole apply, naming each path and its kind.
// Nothing is opened to find out: the kind comes from os.Lstat alone.
//
// It runs for install, update and the dry-run preview alike — every apply
// passes through seamApply — so the preview is the refusal the live run
// gives. The write itself is unchanged in this slice (a plain write onto the
// path): an entry swapped in AFTER this inspection is still written through.
// That window is documented in README.agent.md as a known limit; this
// preflight closes the standing entry, not the race.
func preflightApplyDestinations(target, staging string, cls *substrate.Classifier) error {
	rels, err := applyDestinations(target, staging, cls)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	checked := map[string]bool{}
	var problems []string
	note := func(problem string) {
		if !seen[problem] {
			seen[problem] = true
			problems = append(problems, problem)
		}
	}
	for _, rel := range rels {
		if problem := destinationProblem(target, rel, false); problem != "" {
			note(problem)
		}
		// Every directory the file would be written into, up to the target
		// root. A directory checked once was checked together with all of
		// its own ancestors.
		for dir := path.Dir(rel); dir != "." && dir != "/" && dir != ""; dir = path.Dir(dir) {
			if checked[dir] {
				break
			}
			checked[dir] = true
			if problem := destinationProblem(target, dir, true); problem != "" {
				note(problem)
			}
		}
	}
	if len(problems) == 0 {
		return nil
	}
	sort.Strings(problems)
	return &applyDestinationRefusal{problems: problems}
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
	info, err := os.Lstat(filepath.Join(target, filepath.FromSlash(rel)))
	switch {
	case err == nil:
		if wantDir {
			if info.IsDir() {
				return ""
			}
			return fmt.Sprintf("%s is %s, not a directory (a managed file would be written into it)", rel, liveEntry{state: liveEntryNotRegular, info: info}.kind())
		}
		if info.Mode().IsRegular() {
			return ""
		}
		return fmt.Sprintf("%s is %s, not a regular file", rel, liveEntry{state: liveEntryNotRegular, info: info}.kind())
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return ""
	default:
		return fmt.Sprintf("%s could not be inspected (%v)", rel, err)
	}
}
