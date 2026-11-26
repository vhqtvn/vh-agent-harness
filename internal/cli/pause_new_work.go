package cli

// pause_new_work.go implements the `vh-agent-harness pause-new-work` verb, the
// operator UX for the repo-scoped pause on NEW work across enumerated dispatch
// entrypoints (memo-4).
//
// NAMING HONESTY (load-bearing): this is NOT 'global ESTOP', NOT 'pause every
// agent', NOT an agent-loop interlock, NOT an abort/kill switch. It engages a
// sentinel file under .opencode/state/ that the JS contract
// (.opencode/scripts/pause-new-work.js), the OpenCode plugin
// (.opencode/plugins/pause-new-work.js), and the Python bgshell port all read
// to REFUSE covered NEW-work admissions. In-flight work is NEVER touched:
// nothing running is cancelled or signalled. Finishability is NOT guaranteed,
// though — a workflow stalls at any step that needs a new child dispatch until
// the pause is disengaged (the --help text states this; keep both in step).
//
// The Go binary owns the sentinel WRITE/DELETE operations so engage/status/
// disengage work from a plain terminal with no node dependency, and so status
// is reachable even under a degraded read. The READ contract is mirrored
// verbatim from the JS module (one source of truth — keep in lockstep):
//
//	sentinel absent                 -> disengaged (permit)
//	sentinel present + valid        -> engaged
//	sentinel present + malformed    -> engaged (fail-safe)
//	sentinel present + unreadable   -> engaged (fail-safe)
//	indeterminate FS check failure  -> engaged + DEGRADED
//
// The WRITE side is deliberately narrow. Engage replaces a regular sentinel
// file atomically (temporary file in the same directory, then rename: a reader
// sees the previous sentinel or the new one, never a half-written one). It is
// last-writer-wins and serializes nothing, and it never removes a file it has
// published: only the temporary file it staged is ever cleaned up. A directory
// at the sentinel path is refused by both engage and disengage and is never
// removed; engage also refuses anything else there that is neither a regular
// file nor a symbolic link. A symbolic link is written THROUGH by engage — to
// the file the filesystem resolves it to, which engage confirms against the
// sentinel path before the write and, as a report only, after it — and removed
// AS A LINK by disengage, exactly as before.
//
// The sentinel lives under stateRoot = OPENCODE_STATE_ROOT (override) or
// <repoRoot>/.opencode/state. That subtree is drift-exempt
// (internal/drift/drift.go managedSubtreesToSkip includes .opencode/state), so
// creating/removing the sentinel never trips managed-drift.

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/vhqtvn/vh-agent-harness/internal/runshape"
)

const pauseSentinelFilename = "pause-new-work.json"

var pauseNewWorkCmd = &cobra.Command{
	Use:   "pause-new-work",
	Short: "Manage the repo-scoped pause on NEW work (engage / status / disengage)",
	Long: `Manage the repo-scoped pause on NEW work across enumerated dispatch entrypoints.

This is NOT a global pause, NOT an abort/kill switch, and NOT an agent-loop
interlock. When engaged, a sentinel file is written under .opencode/state/ that
the covered dispatch seams below read to REFUSE new child dispatch with a clear
message.

Pausing cancels nothing: it sends no signal and stops no running process or
OpenCode response. It does NOT guarantee that a running workflow can finish. A
workflow stalls at its next step whenever that step needs a new child dispatch,
until the pause is disengaged.

Covered seams (refused when engaged):
  - OpenCode TaskTool dispatch (@subagent / new child task), which is every
    new subagent. A commit hand-off is such a dispatch: a session that has not
    yet handed off to its committer cannot start that hand-off while paused.
  - coordination task activation (ready->working only). A working->working
    resume, or a takeover, of a card that still has a valid owner is
    continuation and stays available; a working card with no recoverable owner
    or claim time is read as ready and refused.
  - bgshell launch + resume (NEW spawn; the stop path is untouched)
  - the dispatch commands /implement /implement-goal /research /solution-brief
    /deep-research (the "begin new delegated work" class; names match exactly
    and are case-sensitive)

Also fails while engaged: any command that runs by spawning a child task
(subtask: true in its frontmatter). Such a command is admitted by name, because
it is not on the dispatch-command list, and is then refused when it dispatches
that child.

Every other command is admitted by name and completes only if it needs no new
child dispatch. Deliberately NOT blocked: ordinary chat, diagnostic tools,
ordinary non-dispatch tool calls by a running turn, /resume-task (it is BOTH a
new-dispatch AND a continuation entry point — the precise ready->working gate in
activateCoordinationTask is the seam, so blanket-blocking the command would
forbid in-flight continuation), and /write-task (it creates candidate transport
and does not begin execution).

Not covered: processes started outside bgshell, and other checkouts (one
sentinel per checkout, linked git worktrees included, unless
OPENCODE_STATE_ROOT points them at one shared state root). These verbs locate
the harness install from the current directory first and apply
OPENCODE_STATE_ROOT only inside one: outside any install, engage errors, while
status and disengage report disengaged without consulting the override, even
if a sentinel exists at the override root. A relative OPENCODE_STATE_ROOT is
resolved against the current directory each time it is used, so run these
verbs from the directory the readers run in, or use an absolute path. Engage
and disengage are operator-driven only; there is no auto-engagement.

Subcommands:
  engage [reason]    write the sentinel; refuse covered new child dispatch
  status             report engaged / disengaged / degraded
  disengage          remove the sentinel; resume ordinary operation

Run with no subcommand to print status.`,
	Args: cobra.NoArgs,
	RunE: runPauseStatusFromRoot,
}

var pauseEngageCmd = &cobra.Command{
	Use:   "engage [reason]",
	Short: "Engage the pause on new work (write the sentinel)",
	Long: `Engage the repo-scoped pause on new work.

Writes the sentinel file under .opencode/state/ (or under OPENCODE_STATE_ROOT
when it is set). Covered dispatch seams will
refuse new child dispatch with a clear message. Nothing running is cancelled,
but a workflow whose next step needs a new child dispatch stalls until you
disengage. An optional reason string is stored as advisory metadata in the
sentinel.

The sentinel file is written atomically. Engage refuses to replace anything at
the sentinel path that is neither a regular file nor a symbolic link (a
directory, for example) and leaves it in place.`,
	Args: cobra.ArbitraryArgs,
	RunE: runPauseEngage,
}

var pauseStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Report the pause-on-new-work state",
	Long: `Report whether the pause on new work is engaged, disengaged, or degraded.

Exits 0 whenever the state can be reported: engaged, disengaged, degraded (the
sentinel could not be read cleanly, so the pause counts as engaged), or no
harness installation found. Exits non-zero when the state cannot be
determined because the harness project root cannot be resolved, for example
from a malformed run-shape.yml; the sentinel is neither read nor written then.
A usage error (an unknown flag or a stray argument) also exits non-zero, as for
any command.`,
	Args: cobra.NoArgs,
	RunE: runPauseStatus,
}

var pauseDisengageCmd = &cobra.Command{
	Use:   "disengage",
	Short: "Disengage the pause on new work (remove the sentinel)",
	Long: `Disengage the repo-scoped pause on new work.

Removes the sentinel file so covered dispatch seams resume permitting new work.
A no-op (exit 0) when the sentinel is already absent. A directory at the
sentinel path is never removed: disengage reports an error and leaves it in
place, so remove it by hand if that is what you intend.`,
	Args: cobra.NoArgs,
	RunE: runPauseDisengage,
}

func init() {
	pauseNewWorkCmd.AddCommand(pauseEngageCmd, pauseStatusCmd, pauseDisengageCmd)
}

// pauseProjectRoot resolves the harness project root from the current working
// directory by walking up for the run-shape marker. Returns "" when no harness
// install is found in any parent.
func pauseProjectRoot() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return pauseProjectRootFor(cwd)
}

// pauseProjectRootFor is pauseProjectRoot starting from dir instead of the
// process cwd: the harness install that encloses dir, located by the same walk
// for the same marker, or "" when there is none. The advisory surfaces
// (doctor, uninstall) resolve through it, so each reports exactly the sentinel
// `pause-new-work status` reports for that directory — including its silence
// outside any install, where the override is not consulted.
func pauseProjectRootFor(dir string) (string, error) {
	root, _, err := runshape.FindForRoot(dir)
	if err != nil {
		return "", err
	}
	return root, nil
}

// pauseStateRoot mirrors the JS contract: OPENCODE_STATE_ROOT override, else
// <repoRoot>/.opencode/state.
//
// A relative override is normalized against the EXISTING process cwd — never
// against an invented root such as the repo root or the binary's directory —
// and returned as an absolute path, so every path the verbs report and touch
// is the one the readers resolve. It is evaluated against the cwd on each
// call; no verb changes directory, so within one run it is a single
// destination. From another directory the same relative name still names
// another destination, exactly as it does for the readers: use an absolute
// path to share one state root.
func pauseStateRoot(repoRoot string) string {
	override := strings.TrimSpace(os.Getenv("OPENCODE_STATE_ROOT"))
	if override == "" {
		return filepath.Join(repoRoot, ".opencode", "state")
	}
	if filepath.IsAbs(override) {
		return override
	}
	if abs, err := filepath.Abs(override); err == nil {
		return abs
	}
	return override
}

func pauseSentinelPath(repoRoot string) string {
	return filepath.Join(pauseStateRoot(repoRoot), pauseSentinelFilename)
}

// pauseReadState mirrors readPauseState in the JS contract. Returns engaged,
// degraded, and advisory metadata. Existence is the authority; content is
// advisory. A single os.ReadFile is both existence check and content read (no
// stat-then-read TOCTOU).
func pauseReadState(repoRoot string) (engaged, degraded bool, meta map[string]any, readErr error) {
	sp := pauseSentinelPath(repoRoot)
	raw, err := os.ReadFile(sp)
	if err != nil {
		if os.IsNotExist(err) {
			return false, false, nil, nil
		}
		// Indeterminate filesystem failure -> fail safe + degraded.
		return true, true, nil, err
	}
	// Present -> engaged. Parse advisory metadata defensively.
	var parsed map[string]any
	if len(strings.TrimSpace(string(raw))) > 0 {
		if jerr := json.Unmarshal(raw, &parsed); jerr != nil {
			parsed = nil // malformed content: engaged, NOT degraded
		}
	}
	return true, false, parsed, nil
}

// pauseFileKind names what sits at a path when it is neither a regular file
// nor a symbolic link, for the refusal message.
func pauseFileKind(mode os.FileMode) string {
	switch {
	case mode.IsDir():
		return "a directory"
	case mode&os.ModeNamedPipe != 0:
		return "a named pipe"
	case mode&os.ModeSocket != 0:
		return "a socket"
	case mode&os.ModeDevice != 0:
		return "a device"
	default:
		return "not a regular file"
	}
}

// pauseWriteTarget returns the path engage writes for the sentinel path sp.
//
// A symbolic link keeps the meaning the in-place write always gave it: engage
// writes THROUGH the link. The returned path is the file the filesystem itself
// opens at sp — the final regular file the chain names, or the (missing) path
// a dangling link names, which engage then creates; the link itself is left in
// place. Anything else that exists there — a directory, a named pipe, a
// socket, a device — is refused: the in-place write failed on a directory and
// could block on a pipe, and replace-by-rename would silently swap such a node
// out.
//
// The chain is resolved the way the filesystem resolves it, never by cleaning
// the path text. A link may read "alias/../x" while alias is itself a link to
// another directory: the filesystem walks into alias first and lands beside
// ITS parent, which is not the directory the link sits in. Cleaning ".."
// lexically would name the file beside the link instead, and engage would
// replace that one. So every hop hands the directory part of the next
// candidate to filepath.EvalSymlinks uncleaned, and nothing here joins or
// cleans text that still contains a link. Engage then asks the filesystem to
// confirm the answer (pauseResolvesTo) before it writes and again after.
func pauseWriteTarget(sp string) (string, error) {
	dir, base := filepath.Split(sp) // Split does not clean: "alias/.." must survive
	current, err := pauseResolvedJoin(dir, base)
	if err != nil {
		return "", err
	}
	// The kernel gives up on a link chain after a bounded number of hops;
	// this walk stops on its own instead of looping on a cycle.
	for hop := 0; hop < 40; hop++ {
		info, err := os.Lstat(current)
		if err != nil {
			if os.IsNotExist(err) {
				return current, nil
			}
			return "", err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			if info.Mode().IsRegular() {
				return current, nil
			}
			return "", fmt.Errorf("refusing to replace %s: it is %s, not a sentinel file; remove it by hand if that is what you intend", current, pauseFileKind(info.Mode()))
		}
		if current, err = pauseNextHop(current); err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("%s: too many levels of symbolic links", sp)
}

// pauseNextHop returns the path the symbolic link at current names. The link
// text is never cleaned: a relative target is appended to the link's own
// directory (already resolved) as-is, and only the final name is joined.
func pauseNextHop(current string) (string, error) {
	link, err := os.Readlink(current)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(link) {
		link = filepath.Dir(current) + string(filepath.Separator) + link
	}
	dir, base := filepath.Split(link)
	return pauseResolvedJoin(dir, base)
}

// pauseResolvedJoin resolves dir through the filesystem — every symlink in
// it, and every ".." that follows one — and appends base. dir must exist.
func pauseResolvedJoin(dir, base string) (string, error) {
	if dir == "" {
		dir = "."
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, base), nil
}

// pauseStatFile is the stat pauseResolvesTo looks through. It is a variable
// only so a test can put another writer's publication, or a wrong answer,
// between the looks.
var pauseStatFile = os.Stat

// pauseResolvesTo reports whether the sentinel path sp resolves, exactly as
// every reader follows it, to the file at target. This is what keeps a
// write-through from ever landing on a file the sentinel path does not
// resolve to — the reason pauseWriteTarget's arithmetic is confirmed rather
// than trusted.
//
// The read is stable: target is looked at on both sides of the look through
// sp, and a target that appeared, vanished, or was replaced in between
// reports changed — NOT a mismatch. A single pair of looks could not tell
// "the sentinel path never named this file" from "another engage published
// after me", and acting on the second as if it were the first is how an
// earlier writer would undo a later one.
func pauseResolvesTo(sp, target string) (resolves, changed bool) {
	before, errBefore := pauseStatFile(target)
	through, errThrough := pauseStatFile(sp)
	after, errAfter := pauseStatFile(target)
	if errBefore != nil || errAfter != nil || !os.SameFile(before, after) {
		return false, true
	}
	if errThrough != nil {
		return false, false // the sentinel path names no file at all
	}
	return os.SameFile(through, before), false
}

// pauseResolveWriteTarget is the target resolution engage uses. It is a
// variable only so a test can hand engage a wrong answer and prove that the
// filesystem confirmation refuses it.
var pauseResolveWriteTarget = pauseWriteTarget

// pauseRenameFile is the rename step of pauseReplaceFile. It is a variable
// only so a test can force the failure that exercises the cleanup path.
var pauseRenameFile = os.Rename

// pauseCreateSibling exclusively creates a new, uniquely named file next to
// base in dir, with perm under the process umask.
func pauseCreateSibling(dir, base string, perm os.FileMode) (*os.File, error) {
	for attempt := 0; attempt < 8; attempt++ {
		var raw [6]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return nil, err
		}
		name := filepath.Join(dir, fmt.Sprintf(".%s.%x.tmp", base, raw))
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if os.IsExist(err) {
			continue // that name is taken; draw another
		}
		return f, err
	}
	return nil, fmt.Errorf("%s: no free temporary file name for %s", dir, base)
}

// pauseReplaceFile atomically replaces (or creates) the regular file at path
// with body. The body goes to a uniquely named temporary file in the SAME
// directory (rename is atomic only within one filesystem), which is then
// renamed over path. A reader therefore sees either the previous sentinel or
// the new one, never a partially written one. Any failure before the rename
// removes the temporary file and leaves path exactly as it was; nothing is
// removed after a successful rename, since the temporary name is then free
// for another writer to draw. A process killed between the two steps can
// leave the temporary file behind; it is inert (nothing reads that name) and
// can be deleted by hand.
//
// The file keeps the mode the in-place write used to leave: 0644 under the
// process umask for a new sentinel, and the mode already on disk when an
// existing one is replaced. This is last-writer-wins — it serializes nothing
// and is not a locking protocol.
func pauseReplaceFile(path string, body []byte) error {
	dir, base := filepath.Dir(path), filepath.Base(path)
	perm := os.FileMode(0o644)
	keepMode := false
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		perm, keepMode = info.Mode().Perm(), true
	}
	tmp, err := pauseCreateSibling(dir, base, perm)
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	staged := true // until the rename succeeds, the temporary name is ours alone
	defer func() {
		if staged {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		return err
	}
	if keepMode {
		// Creation applied the process umask; restore the mode it had.
		if err := tmp.Chmod(perm); err != nil {
			tmp.Close()
			return err
		}
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := pauseRenameFile(tmpName, path); err != nil {
		return err
	}
	staged = false
	return nil
}

// pauseEngageSentinel writes the sentinel + advisory metadata.
//
// A sentinel path that is a symbolic link is written THROUGH, to the file the
// filesystem resolves it to. Because that resolution is arithmetic, it is not
// trusted on its own: the filesystem is asked to confirm that the sentinel
// path and the resolved target are the same file before anything existing is
// replaced, and again after the write. A disagreement before the write
// refuses it, so the write never lands somewhere else. A disagreement after
// it is only REPORTED: the published file is left in place, because at that
// point nothing can tell it from a later writer's sentinel, and removing it
// would undo that writer.
func pauseEngageSentinel(repoRoot, reason string) (string, error) {
	sp := pauseSentinelPath(repoRoot)
	if err := os.MkdirAll(filepath.Dir(sp), 0o755); err != nil {
		return sp, err
	}
	target, err := pauseResolveWriteTarget(sp)
	if err != nil {
		return sp, err
	}
	if _, statErr := os.Lstat(target); statErr == nil {
		// An existing file is about to be replaced, so it must already be
		// the one the sentinel path resolves to.
		if resolves, changed := pauseResolvesTo(sp, target); !resolves && !changed {
			return sp, fmt.Errorf("refusing to write %s: the sentinel path %s does not resolve to it; leaving both untouched", target, sp)
		}
	} else if !os.IsNotExist(statErr) {
		return sp, statErr
	}
	trimmed := strings.TrimSpace(reason)
	meta := map[string]any{
		"engaged_at": time.Now().UTC().Format(time.RFC3339),
		"reason":     nil,
	}
	if trimmed != "" {
		meta["reason"] = trimmed
	}
	body, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return sp, err
	}
	body = append(body, '\n')
	if err := pauseReplaceFile(target, body); err != nil {
		return sp, err
	}
	// Through the sentinel path itself, the file just written should now be
	// the one every reader opens. If it is not, that is reported and nothing
	// is removed (see above).
	if resolves, changed := pauseResolvesTo(sp, target); !resolves && !changed {
		return sp, fmt.Errorf("the sentinel path %s does not resolve to the written file %s; the file was left in place", sp, target)
	}
	return sp, nil
}

// pauseDisengageSentinel removes the sentinel. A missing sentinel is a clean
// no-op. A symbolic link is removed as a link (its target is never touched)
// and so is any other file type — EXCEPT a directory, which is refused and
// left in place: it is not a sentinel, the JS contract refuses it too, and
// the operator removes it by hand. The type is checked immediately before the
// removal, on the same path; the two steps are not atomic.
func pauseDisengageSentinel(repoRoot string) (path string, existed bool, err error) {
	sp := pauseSentinelPath(repoRoot)
	info, err := os.Lstat(sp)
	if err != nil {
		if os.IsNotExist(err) {
			return sp, false, nil
		}
		return sp, false, err
	}
	if info.IsDir() {
		return sp, false, fmt.Errorf("refusing to remove %s: it is a directory, not a sentinel file; remove it by hand if that is what you intend", sp)
	}
	if err := os.Remove(sp); err != nil {
		if os.IsNotExist(err) {
			return sp, false, nil
		}
		return sp, false, err
	}
	return sp, true, nil
}

func runPauseStatusFromRoot(cmd *cobra.Command, _ []string) error {
	return runPauseStatus(cmd, nil)
}

func runPauseStatus(cmd *cobra.Command, _ []string) error {
	out := cmd.OutOrStdout()
	root, err := pauseProjectRoot()
	if err != nil {
		return err
	}
	if root == "" {
		// No harness install found. Report disengaged rather than erroring so
		// status is always reachable; the sentinel could not exist here anyway.
		fmt.Fprintln(out, "disengaged")
		fmt.Fprintln(out, "  (no harness installation found in this directory or any parent)")
		return nil
	}
	engaged, degraded, meta, readErr := pauseReadState(root)
	sp := pauseSentinelPath(root)
	fmt.Fprintf(out, "sentinel: %s\n", sp)
	if !engaged {
		fmt.Fprintln(out, "state:    disengaged")
		fmt.Fprintln(out, "(ordinary operation; covered new work is permitted)")
		return nil
	}
	if degraded {
		fmt.Fprintln(out, "state:    engaged (DEGRADED)")
		if readErr != nil {
			fmt.Fprintf(out, "  error: %v\n", readErr)
		}
		fmt.Fprintln(out, "  (the sentinel could not be read cleanly; covered new work is refused")
		if info, lerr := os.Lstat(sp); lerr == nil && info.IsDir() {
			// The one degraded shape disengage cannot lift. Say so, instead
			// of offering disengage as the way out.
			fmt.Fprintln(out, "   as a precaution. The sentinel path is a directory, which disengage")
			fmt.Fprintln(out, "   never removes: clear it by hand to disengage.)")
			return nil
		}
		fmt.Fprintln(out, "   as a precaution. Recover by disengaging or by correcting the file.)")
		fmt.Fprintf(out, "\nTo disengage: vh-agent-harness pause-new-work disengage\n")
		return nil
	}
	fmt.Fprintln(out, "state:    engaged")
	if v, ok := meta["engaged_at"].(string); ok && v != "" {
		fmt.Fprintf(out, "  engaged_at: %s\n", v)
	}
	if v, ok := meta["reason"].(string); ok && v != "" {
		fmt.Fprintf(out, "  reason:     %s\n", v)
	}
	fmt.Fprintln(out, "(covered new work is refused; in-flight work is unaffected)")
	fmt.Fprintf(out, "\nTo disengage: vh-agent-harness pause-new-work disengage\n")
	return nil
}

func runPauseEngage(cmd *cobra.Command, args []string) error {
	out := cmd.OutOrStdout()
	root, err := pauseProjectRoot()
	if err != nil {
		return err
	}
	if root == "" {
		return fmt.Errorf("no harness installation found in this directory (or any parent); " +
			"run from within a harness-installed repo")
	}
	reason := strings.Join(args, " ")
	sp, err := pauseEngageSentinel(root, reason)
	if err != nil {
		return fmt.Errorf("engage pause: %w", err)
	}
	fmt.Fprintln(out, "engaged")
	fmt.Fprintf(out, "  sentinel: %s\n", sp)
	fmt.Fprintln(out, "  Covered new-work admissions are now refused.")
	fmt.Fprintln(out, "  In-flight work is NOT affected.")
	return nil
}

func runPauseDisengage(cmd *cobra.Command, _ []string) error {
	out := cmd.OutOrStdout()
	root, err := pauseProjectRoot()
	if err != nil {
		return err
	}
	if root == "" {
		// Nothing to disengage; mirror status's reachability stance.
		fmt.Fprintln(out, "disengaged")
		fmt.Fprintln(out, "  (no harness installation found; nothing to remove)")
		return nil
	}
	sp, existed, err := pauseDisengageSentinel(root)
	if err != nil {
		return fmt.Errorf("disengage pause: %w", err)
	}
	fmt.Fprintln(out, "disengaged")
	fmt.Fprintf(out, "  sentinel: %s\n", sp)
	if existed {
		fmt.Fprintln(out, "  (removed; covered new work is permitted again)")
	} else {
		fmt.Fprintln(out, "  (sentinel was already absent; ordinary operation)")
	}
	return nil
}

// ---- advisory view of a present sentinel -----------------------------------
//
// doctor and uninstall tell an operator that the pause is on. They only
// describe it: the state they report is read with the helpers the status verb
// uses, and nothing they print is a condition of anything — not of doctor's
// verdict, not of uninstall's exit code.

// pauseTextCap bounds how many runes of one sentinel-provided text reach a
// line of output. A longer text is cut and ends with "...".
const pauseTextCap = 200

// pauseNotice is the advisory view of a PRESENT pause sentinel. Every field
// that came out of the sentinel has been through pauseSanitizeText, so each
// can be printed on one line as it stands.
type pauseNotice struct {
	degraded bool   // the sentinel could not be read cleanly; it still counts as engaged
	path     string // where the sentinel lives
	since    string // engaged_at as the sentinel records it; "" when it records none
	age      string // how long ago engaged_at was, e.g. "3d2h"; "" when unknown (see withAge)
	ageWhy   string // why age is unknown; "" when it is known or there is no engaged_at
	reason   string // the reason recorded at engage; "" when there is none
	readErr  string // what made the read degraded; "" unless degraded
}

// pauseNoticeFor reports the pause sentinel of the harness install that
// encloses dir.
//
// present is false when there is nothing to report: no harness install
// encloses dir, or the sentinel is absent. err is non-nil only when the
// install cannot be located at all (a malformed run-shape.yml). The state is
// then unknown, which is neither present nor absent, and the caller decides
// what to say about it. Age is not filled in here; see withAge.
func pauseNoticeFor(dir string) (n pauseNotice, present bool, err error) {
	root, err := pauseProjectRootFor(dir)
	if err != nil || root == "" {
		return pauseNotice{}, false, err
	}
	engaged, degraded, meta, readErr := pauseReadState(root)
	if !engaged {
		return pauseNotice{}, false, nil
	}
	n = pauseNotice{degraded: degraded, path: pauseSentinelPath(root)}
	if degraded {
		n.readErr = pauseSanitizeText(readErr.Error())
		return n, true, nil
	}
	n.since = pauseMetaString(meta, "engaged_at")
	n.reason = pauseMetaString(meta, "reason")
	return n, true, nil
}

// withAge fills in how long ago the sentinel says the pause was engaged, as of
// now. Nothing is filled when the sentinel records no engaged_at. An
// engaged_at that is not an RFC 3339 timestamp, or that is later than now,
// leaves age empty and says why in ageWhy: a negative age is never reported.
func (n pauseNotice) withAge(now time.Time) pauseNotice {
	if n.since != "" {
		n.age, n.ageWhy = pauseAgeSince(n.since, now)
	}
	return n
}

// pauseMetaString returns meta[key] sanitized, or "" unless it is a non-empty
// string. A nil meta (malformed sentinel content) yields "".
func pauseMetaString(meta map[string]any, key string) string {
	v, ok := meta[key].(string)
	if !ok || v == "" {
		return ""
	}
	return pauseSanitizeText(v)
}

// pauseAgeSince reports how long before now the RFC 3339 timestamp since was
// (fractional seconds are accepted; so is any offset). why says why there is
// no age when there is none: an unparsable timestamp, one later than now, or
// one so old that the interval overflows time.Duration (about 292 years) —
// that last would otherwise render as the Duration's ceiling, not as a
// measurement.
func pauseAgeSince(since string, now time.Time) (age, why string) {
	t, err := time.Parse(time.RFC3339, since)
	if err != nil {
		return "", "unrecognized timestamp"
	}
	if t.After(now) {
		return "", "timestamp is in the future"
	}
	d := now.Sub(t)
	if d == time.Duration(1<<63-1) {
		return "", "timestamp is too far in the past"
	}
	return pauseAgeString(d), ""
}

// pauseAgeString renders d, which must not be negative, as a compact age: the
// two most significant of days, hours, minutes and seconds, truncated. 90h15m
// is "3d18h", 3h5m2s is "3h5m", 300ms is "0s".
func pauseAgeString(d time.Duration) string {
	days := int64(d / (24 * time.Hour))
	hours := int64(d / time.Hour % 24)
	minutes := int64(d / time.Minute % 60)
	seconds := int64(d / time.Second % 60)
	switch {
	case days > 0:
		return fmt.Sprintf("%dd%dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("%dh%dm", hours, minutes)
	case minutes > 0:
		return fmt.Sprintf("%dm%ds", minutes, seconds)
	default:
		return fmt.Sprintf("%ds", seconds)
	}
}

// pauseSanitizeText makes sentinel-provided text safe to print on one line.
//
// The reason and engaged_at in a sentinel are written by whoever engaged the
// pause and shown to everyone who runs doctor or uninstall, so they are
// untrusted: they must not be able to restyle the terminal, rearrange the
// line, or add lines. Three steps, in order:
//
//  1. terminal escape sequences are removed whole (pauseStripEscapes);
//  2. of what remains, every white-space rune (unicode.IsSpace: tab, newline,
//     carriage return, no-break space, the Unicode line and paragraph
//     separators, ...) keeps the word break it stands for and becomes one
//     space; every other rune is kept only when printable (unicode.IsPrint).
//     That drops all remaining control characters, invalid UTF-8, format
//     characters (bidi overrides, zero-width characters), and private-use or
//     unassigned runes;
//  3. runs of spaces collapse to one, both ends are trimmed, and the result is
//     cut to pauseTextCap runes (a cut text ends with "...");
//
// The result therefore never contains a control character or a line break, and
// is at most pauseTextCap + 3 runes long.
func pauseSanitizeText(s string) string {
	s = strings.ToValidUTF8(pauseStripEscapes(s), "")
	var b strings.Builder
	b.Grow(len(s))
	written := 0   // runes written so far
	space := false // the last rune written was a space
	truncated := false
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			r = ' '
		case !unicode.IsPrint(r):
			continue
		}
		if r == ' ' {
			if space || b.Len() == 0 {
				continue // no leading space and no doubled space
			}
			space = true
		} else {
			// ">=", not "==": a space is written without being tested
			// against the cap (it may still be trimmed), so the count can
			// already be past the cap here. An equality gate would then
			// never match again and nothing after that space would be cut.
			if written >= pauseTextCap {
				truncated = true
				break
			}
			space = false
		}
		b.WriteRune(r)
		written++
	}
	out := strings.TrimRight(b.String(), " ")
	if truncated {
		out += "..."
	}
	return out
}

// pausePathForDisplay is the path p as it may be printed inside a one-line
// note: as it stands when every rune in it is printable, and Go-quoted
// otherwise (a line break, an escape byte or any other non-printable rune
// shows as an escape), so a path can no more break a line than a reason can.
// It is deliberately not pauseSanitizeText: a path is an address, so it is
// kept whole — spaces are not collapsed and nothing is cut.
func pausePathForDisplay(p string) string {
	if !utf8.ValidString(p) {
		return strconv.Quote(p)
	}
	for _, r := range p {
		if !unicode.IsPrint(r) {
			return strconv.Quote(p)
		}
	}
	return p
}

// pauseStripEscapes removes terminal escape sequences from s: CSI (ESC [
// followed by parameter and intermediate bytes and one final byte), the string
// sequences OSC, DCS, SOS, PM and APC (ended by ST or BEL, or by the end of s
// when unterminated), and any other ESC together with the byte after it. Bytes
// that are not part of a sequence are copied as they are.
func pauseStripEscapes(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != 0x1b {
			b.WriteByte(s[i])
			i++
			continue
		}
		i++ // ESC
		if i >= len(s) {
			break
		}
		switch s[i] {
		case '[': // CSI
			i++
			for i < len(s) && s[i] >= 0x30 && s[i] <= 0x3f { // parameter bytes
				i++
			}
			for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f { // intermediate bytes
				i++
			}
			if i < len(s) && s[i] >= 0x40 && s[i] <= 0x7e { // final byte
				i++
			}
		case ']', 'P', 'X', '^', '_': // OSC, DCS, SOS, PM, APC: until ST or BEL
			i++
			for i < len(s) {
				if s[i] == 0x07 {
					i++
					break
				}
				if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
					i += 2
					break
				}
				i++
			}
		default: // ESC plus one final byte (or anything else that followed it)
			i++
		}
	}
	return b.String()
}
