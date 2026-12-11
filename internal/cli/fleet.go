package cli

// fleet.go — `vh-agent-harness fleet` (Handoff H3): a thin, allowlisted,
// SEQUENTIAL runner over the existing in-process per-repo update.
//
// It is NOT a new resolver, a preference writer, or a daemon. The operator's
// pain it answers is "one change across 10+ repositories still means running
// update in each": fleet runs the SAME apply that `vh-agent-harness update
// --target <repo>` runs (executeRepoUpdate) over an explicit, operator-written
// allowlist — preview first, per-repo outcomes, exception preservation,
// aggregate non-success on partial failure, safe reruns, restart guidance.
//
// Safety model (Decision 9: thin runner gates):
//
//   - The allowlist is $XDG_CONFIG_HOME/vh-agent-harness/fleet.json (else
//     ~/.config/vh-agent-harness/fleet.json). The harness NEVER creates or
//     writes it. No repository outside it is ever written (the allowlist and
//     the user-level roster are read, as every update reads them).
//   - No auto-discovery, no globs, no shell interpolation, no --allowlist
//     bypass of the canonical path, no parallel fan-out, no adoption of an
//     uninitialized directory, no mode/capability mutation in a target.
//   - The runner only invokes the existing update path, so the destination
//     preflight, the foreign-file refusals, and the roster compiler's
//     refusals all still apply. The fleet has NO write of its own: its
//     report is stdout (the per-repository lines and the summary line), and
//     an operator who wants to keep it redirects stdout to a file.
//
//   - Flag state is per invocation: every execution parses its arguments
//     into a fresh value (parseFleetFlags). Nothing is stored on the command
//     between runs, so one run's --only / --fail-fast can never reach the
//     next one.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"unicode"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/vhqtvn/vh-agent-harness/internal/lineage"
	"github.com/vhqtvn/vh-agent-harness/internal/ownership"
	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
	"github.com/vhqtvn/vh-agent-harness/internal/schema"
	"github.com/vhqtvn/vh-agent-harness/internal/substrate"
)

// --- vocabulary ---------------------------------------------------------------
//
// The per-repo tokens are a machine contract (the per-repository lines and
// the summary line are consumed by scripts); keep them stable.

const (
	fleetVerbList    = "list"
	fleetVerbPreview = "preview"
	fleetVerbApply   = "apply"

	// `fleet list` entry states.
	fleetStateEnabled  = "enabled"
	fleetStateExcluded = "excluded"

	// `fleet list` compatibility states (compat=...).
	fleetCompatOK                  = "ok"
	fleetCompatMissing             = "missing"
	fleetCompatNotDir              = "not-dir"
	fleetCompatUninitialized       = "uninitialized"
	fleetCompatInvalidProfile      = "invalid-profile"
	fleetCompatStaleSourceCheckout = "stale-source-checkout"
	// fleetCompatNonRegularLineage is outside the brief's six-value
	// vocabulary on purpose: the lineage record is read (not only inspected)
	// by the update path, so an entry that is not a regular file there would
	// block the run. The fleet names that state instead of driving the
	// update into it.
	fleetCompatNonRegularLineage = "non-regular-lineage"

	// `fleet preview` / `fleet apply` per-repo statuses (status=...).
	fleetStatusWouldChange = "would-change"
	fleetStatusUnchanged   = "unchanged"
	fleetStatusUpdated     = "updated"
	fleetStatusSkipped     = "skipped"
	fleetStatusRefused     = "refused"
	fleetStatusFailed      = "failed"
	fleetStatusIncomplete  = "incomplete"

	// restart=... tokens.
	fleetRestartLikely   = "likely"
	fleetRestartNo       = "no"
	fleetRestartRequired = "required"

	fleetOpencodeConfig = "opencode.jsonc"
	fleetSkillsPrefix   = ".opencode/skills/"
)

// fleetRestartGuidance is printed after `fleet apply` whenever at least one
// repository needs a restart; the harness cannot restart running sessions.
const fleetRestartGuidance = "Restart OpenCode in these repositories (the harness cannot restart running OpenCode sessions):"

// fleetAllowlistTemplate is printed (verbatim) when the allowlist is absent.
// The harness never writes the file; the operator creates it by hand.
const fleetAllowlistTemplate = `{
  "version": 1,
  "repos": [
    { "path": "/abs/path/to/repo-a", "note": "api service" },
    { "path": "~/repo/repo-b" },
    { "path": "../sibling-repo", "enabled": false, "note": "paused" }
  ]
}`

// errFleetAllowlistAbsent is the sentinel behind "no allowlist at <path>".
var errFleetAllowlistAbsent = errors.New("no allowlist found")

// --- commands -----------------------------------------------------------------

// fleetCmd is the parent verb. No-args prints its help; an unexpected token
// is an unknown-command error (same idiom as overlay/redlines/root).
var fleetCmd = &cobra.Command{
	Use:   "fleet",
	Short: "Run the existing update over an explicit allowlist of repositories (list / preview / apply)",
	Long: `Run the existing in-process update, sequentially and in allowlist order, over
the repositories named in an operator-written allowlist:

  $XDG_CONFIG_HOME/vh-agent-harness/fleet.json   (XDG set, absolute)
  else $HOME/.config/vh-agent-harness/fleet.json

The harness NEVER creates or writes the allowlist. It is strict JSON:
  { "version": 1, "repos": [ { "path": "<path>", "enabled": true, "note": "..." } ] }
  - version   required, must be 1
  - repos     required array (may be empty); run sequentially in order
  - path      required: absolute, ~/..., or relative to the allowlist's directory.
              No $VAR, glob, or backtick is ever expanded; ~user is refused.
  - enabled   optional, default true; false skips the entry without touching disk
  - note      optional display string
Unknown keys, null documents/entries, and duplicate resolved paths are refused
before any repository is touched.

The allowlist is an operator input, not a managed path: it is inspected before
it is opened (a directory, a named pipe, or a socket at the path is refused),
and a symbolic link is followed only when its target is a regular file (so a
dotfiles manager may link it).

Fence: no repository outside the allowlist is ever written, and nothing
persistent is written to target repositories or operator configuration except
by "fleet apply" itself (the update dry-run stages under the system temp
directory and removes it; the allowlist and the user-level roster are read, as
every update reads them). "fleet apply" writes exactly what a plain
"vh-agent-harness update" writes per repository: the fleet has no equivalent
of --prune-orphans, --allow-stale-corpus, --allow-broken-cohort, or -f. The
fleet has NO write of its own: its report is stdout (the per-repository lines
and the summary line); redirect stdout to keep it. No auto-discovery, no globs,
no parallel fan-out, no daemon, no adoption of an uninitialized directory, and
no mode or capability mutation in a target profile. The runner only invokes the
same update path as "vh-agent-harness update --target <repo>", so the
destination preflight, the foreign-file refusals, and the roster compiler's
refusals all still apply.

Subcommands:
  list      validate the allowlist and inspect each repository (read-only)
  preview   compatibility check + the in-process update dry-run (nothing persistent is written)
  apply     preview each repository, then apply it (no --yes needed)`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return cmd.Help()
		}
		return fmt.Errorf("unknown command %q for %q", args[0], cmd.CommandPath())
	},
}

// fleetFlags holds the parsed flags of ONE fleet verb execution. A fresh
// value is built by parseFleetFlags for every execution, so flag state is
// per-invocation by construction: nothing parsed lives on the command
// between runs and no reset helper is needed.
type fleetFlags struct {
	only      []string
	keepGoing bool
	failFast  bool
	verbose   bool
}

// The flag usage strings. One definition serves both registrations: the
// command's own (display-only) flag set that --help prints, and the fresh
// per-invocation set parseFleetFlags parses.
const (
	fleetUsageOnly      = "restrict the run to this allowlist path (repeatable; matched by the raw allowlist path or by its resolved absolute path); an EMPTY value or an unmatched value is a usage error and nothing runs"
	fleetUsageKeepGoing = "continue after a refused, failed, or incomplete repository and exit non-zero at the end (this is the default)"
	fleetUsageFailFast  = "stop at the first refused, failed, or incomplete repository; the remaining ones are not processed"
	fleetUsageVerbose   = "print the update path's captured report (preserved and diverged paths with their reasons, orphan-skill guidance, the compiled-roster preview, the lineage line) indented under each repository; off by default"
)

func init() {
	list := newFleetVerbCmd(fleetVerbList,
		"Validate the allowlist and inspect each repository (read-only; no render, no writes)",
		`Validate the allowlist and inspect each selected repository READ-ONLY: no render
and no writes. Per repository:

  REPO  <path>  state=<enabled|excluded>  compat=<ok|missing|not-dir|uninitialized|invalid-profile|stale-source-checkout|non-regular-lineage>  roster_cap=<yes|no|->  roster_mode=<inherit|repo-only|disabled|unset|->  version=<template.ref|none|unreadable|->
    note: <note>
    reason: <error>

version is "-" while the repository is still incompatible (the lineage record
that carries the template ref is read only for a compatible repository).
Exits non-zero when any selected enabled repository is not ok.`,
		runFleetList)
	preview := newFleetVerbCmd(fleetVerbPreview,
		"Compatibility check plus the in-process update dry-run, sequentially (nothing persistent is written)",
		`Run the compatibility check and then the in-process update dry-run for each
selected repository, sequentially in allowlist order. Nothing persistent is
written to target repositories or operator configuration: the update dry-run
stages under the system temp directory and removes it. The fleet has no write
of its own; its report is stdout.

Per repository:
  REPO  <path>  status=<would-change|unchanged|skipped|refused|failed>  restart=<likely|no|->  outcomes="<summary>"
    reason: <error or refusal, with its remedy>
    rejected: <a {file:} reference of opencode.jsonc that would leave the repository (its rule) — not read, not created>

The change status and the restart hint cover two things: the writes the
seam's dry-run reports, and the agent-model selectors apply would seed (a
missing .local/config/agent-model file that opencode.jsonc references). The
composed AGENTS.md and the context documents are NOT predicted — apply
computes restart from the bytes that really changed, so a repository whose
only change is a recomposition or a context document can preview
restart=no and apply with restart=required.

A repository whose live update would be refused by the cohort-link preflight
is reported as refused here too (the fleet has no --allow-broken-cohort).
Exits non-zero when any selected enabled repository is refused or failed.`,
		runFleetPreview)
	apply := newFleetVerbCmd(fleetVerbApply,
		"Preview, then apply the existing update to each selected repository (sequential)",
		`Preview each selected repository first, then apply it — always in that order,
sequentially in allowlist order. There is no interactive confirmation and no
--yes: the explicit allowlist, the required valid profile, the per-repo
preview, and the existing update refusals are the safeguards.

Per repository:
  REPO  <path>  status=<updated|unchanged|skipped|refused|failed|incomplete>  restart=<required|no|->  outcomes="<summary>"
    reason: <...>
    rejected: <a {file:} reference of opencode.jsonc that would leave the repository (its rule) — not read, not created>

updated means at least one tracked path's bytes changed (tracked: every path
the update path reports written, the paths it writes after the seam apply —
context documents, the composed AGENTS.md, seeded run-shape and agent-model
selectors — and the paths snapshotted before the apply); unchanged means none
did. A repository that fails after its live writes landed is reported with
those writes and the restart they require. After the loop, repositories whose
opencode.jsonc, a {file:}-referenced path, the roster artifact, or a skill
changed are listed under a restart notice — including a repository that
failed or is incomplete after live writes landed. Exits non-zero when any
selected enabled repository is refused, failed, or incomplete.`,
		runFleetApply)
	fleetCmd.AddCommand(list, preview, apply)
}

// newFleetVerbCmd builds one fleet verb. Flag parsing is taken over from
// cobra (DisableFlagParsing): every execution parses its arguments into a
// fresh fleetFlags (parseFleetFlags), so flag state is per-invocation. The
// command's own flag set is display-only — it exists so --help lists the
// flags — and is never parsed into.
func newFleetVerbCmd(verb, short, long string, run func(cmd *cobra.Command, fl *fleetFlags) error) *cobra.Command {
	c := &cobra.Command{
		Use:                verb,
		Short:              short,
		Long:               long,
		SilenceUsage:       true,
		SilenceErrors:      true,
		DisableFlagParsing: true,
		// Positional arguments are refused by parseFleetFlags with cobra's
		// own NoArgs message; cobra must not reject the raw flag arguments.
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) (err error) {
			fl, err := parseFleetFlags(cmd, verb, args)
			if errors.Is(err, errFleetHelp) {
				return cmd.Help()
			}
			if err != nil {
				reportRunErrToStderr(cmd, err)
				return err
			}
			defer func() { reportRunErrToStderr(cmd, err) }()
			return run(cmd, fl)
		},
	}
	fleetDisplayFlags(c, verb)
	return c
}

// errFleetHelp marks an explicit --help / -h: the verb prints its help and
// exits 0, as cobra does by default. The fleet handles the flag itself
// because cobra's help handling is disabled together with flag parsing.
var errFleetHelp = errors.New("help requested")

// fleetDisplayFlags registers the verb's flags on the command's OWN flag
// set, for --help only.
func fleetDisplayFlags(c *cobra.Command, verb string) {
	c.Flags().Var(fleetOnlyDisplay{}, "only", fleetUsageOnly)
	if verb != fleetVerbList {
		c.Flags().Bool("keep-going", false, fleetUsageKeepGoing)
		c.Flags().Bool("fail-fast", false, fleetUsageFailFast)
		c.Flags().Bool("verbose", false, fleetUsageVerbose)
	}
}

// parseFleetFlags parses args into a FRESH fleetFlags — the per-invocation
// state of one execution. A flag error, an empty --only value, --help, and a
// positional argument are all decided here, before the allowlist is read.
func parseFleetFlags(cmd *cobra.Command, verb string, args []string) (*fleetFlags, error) {
	fl := &fleetFlags{}
	fs := pflag.NewFlagSet(cmd.CommandPath(), pflag.ContinueOnError)
	fs.BoolP("help", "h", false, "help for "+verb)
	fs.Var(&fleetOnlyValue{values: &fl.only}, "only", fleetUsageOnly)
	if verb != fleetVerbList {
		fs.BoolVar(&fl.keepGoing, "keep-going", false, fleetUsageKeepGoing)
		fs.BoolVar(&fl.failFast, "fail-fast", false, fleetUsageFailFast)
		fs.BoolVar(&fl.verbose, "verbose", false, fleetUsageVerbose)
	}
	if err := fs.Parse(args); err != nil {
		return nil, fmt.Errorf("fleet %s: %w", verb, err)
	}
	if help, _ := fs.GetBool("help"); help {
		return nil, errFleetHelp
	}
	if rest := fs.Args(); len(rest) > 0 {
		// The message cobra's NoArgs produces for a positional argument.
		return nil, fmt.Errorf("unknown command %q for %q", rest[0], cmd.CommandPath())
	}
	return fl, nil
}

// fleetOnlyValue is the parsed --only flag value: a repeatable list of raw
// path tokens. An EMPTY value is a usage error on EVERY occurrence: an
// explicit "" never clears the values before it, so `--only "" --only /repo`
// and `--only /repo --only ""` are both refused instead of being scoped.
type fleetOnlyValue struct{ values *[]string }

func (v fleetOnlyValue) String() string {
	if v.values == nil || len(*v.values) == 0 {
		return ""
	}
	return "[" + strings.Join(*v.values, ",") + "]"
}

func (v fleetOnlyValue) Set(s string) error {
	if s == "" {
		return errors.New("--only requires a non-empty path (an empty value never clears earlier --only values)")
	}
	*v.values = append(*v.values, s)
	return nil
}

func (v fleetOnlyValue) Type() string { return "stringArray" }

// fleetOnlyDisplay is the --only registration on the command's own,
// display-only flag set. cobra never parses into it; its Set exists only as
// the in-process RESET path; the CLI always parses a fresh fleetOnlyValue.
type fleetOnlyDisplay struct{}

func (fleetOnlyDisplay) String() string   { return "" }
func (fleetOnlyDisplay) Set(string) error { return nil }
func (fleetOnlyDisplay) Type() string     { return "stringArray" }

// --- allowlist: load, read, parse, resolve, select ----------------------------

// fleetAllowlistEntry is one resolved allowlist row.
type fleetAllowlistEntry struct {
	Path     string // raw, as written (trimmed)
	Note     string
	Enabled  bool
	Resolved string // absolute, cleaned
}

// fleetAllowlist is the loaded allowlist.
type fleetAllowlist struct {
	Path    string // absolute location of fleet.json
	Display string // masked display form (never a raw $HOME / $XDG_CONFIG_HOME)
	Dir     string // directory of fleet.json (relative paths resolve against it)
	Repos   []fleetAllowlistEntry
}

// loadFleetAllowlist resolves the canonical allowlist path, reads it
// inspect-first, parses it strictly, resolves every path, and rejects
// duplicate resolved paths — all before any repository is touched. On the
// absent case it returns the allowlist shell (Path/Display set) alongside an
// error wrapping errFleetAllowlistAbsent, so the caller can print the masked
// expected path and the template.
func loadFleetAllowlist() (*fleetAllowlist, error) {
	p, err := resolver.UserConfigFilePath(resolver.UserFleetFileName)
	if err != nil {
		return nil, fmt.Errorf("fleet: resolve the allowlist location: %w", err)
	}
	a := &fleetAllowlist{Path: p, Display: resolver.UserConfigDisplayPath(p), Dir: filepath.Dir(p)}
	raw, err := readFleetAllowlist(a.Path, a.Display)
	if err != nil {
		return a, err
	}
	repos, err := parseFleetAllowlist(raw)
	if err != nil {
		return a, fmt.Errorf("fleet: allowlist %s: %w", a.Display, err)
	}
	seen := make(map[string]int, len(repos))
	for i := range repos {
		e := &repos[i]
		resolved, err := a.resolve(e.Path)
		if err != nil {
			return a, fmt.Errorf("fleet: allowlist %s: repos[%d]: %w", a.Display, i, err)
		}
		if prev, dup := seen[resolved]; dup {
			// Both spellings are the operator's OWN (raw) allowlist paths; the
			// resolved path is deliberately not echoed (it may sit under the
			// home directory).
			return a, fmt.Errorf("fleet: allowlist %s: repos[%d] (%s) resolves to the same path as repos[%d] (%s): each repository may appear once",
				a.Display, i, e.Path, prev, repos[prev].Path)
		}
		seen[resolved] = i
		e.Resolved = resolved
	}
	a.Repos = repos
	return a, nil
}

// fleetCause returns err's cause WITHOUT the path a *fs.PathError carries,
// so a message about the allowlist never echoes a raw location (which may
// sit under the operator's home directory); the masked display path is
// printed instead.
func fleetCause(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// readFleetAllowlist inspects the allowlist path BEFORE opening it, so a
// named pipe, a socket, or a directory there can never block or mislead the
// run. The allowlist is an operator input, not a managed path: a symbolic
// link is followed (dotfiles managers), but its target must be a regular
// file — the rule the roster declaration reader applies (Lstat, and a link's
// target must be regular). display is the masked form used in every message.
func readFleetAllowlist(p, display string) ([]byte, error) {
	info, err := os.Lstat(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("fleet: %w at %s", errFleetAllowlistAbsent, display)
		}
		return nil, fmt.Errorf("fleet: inspect the allowlist at %s: %s", display, fleetCause(err))
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, terr := os.Stat(p)
		if terr != nil {
			reason := "it cannot be resolved"
			switch {
			case errors.Is(terr, fs.ErrNotExist):
				reason = "its target does not exist"
			case isSymlinkLoop(terr):
				reason = "it loops"
			}
			return nil, fmt.Errorf("fleet: the allowlist at %s is a symbolic link but %s; point it at a regular file", display, reason)
		}
		info = target
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("fleet: the allowlist at %s is %s, not a regular file; the fleet never opens it — move the entry aside by hand and create a regular file", display, fileKind(info))
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("fleet: read the allowlist at %s: %s", display, fleetCause(err))
	}
	return raw, nil
}

// isSymlinkLoop reports the ELOOP a stat on a symbolic-link cycle returns.
func isSymlinkLoop(err error) bool { return errors.Is(err, syscall.ELOOP) }

// fleetAllowlistDoc is the raw (untyped) projection of fleet.json. Every field
// is a json.RawMessage so validation — not the decoder — decides what a null,
// a wrong type, or an unknown key means, and the messages stay in the
// operator's vocabulary rather than encoding/json's Go type names.
type fleetAllowlistDoc struct {
	Version json.RawMessage `json:"version"`
	Repos   json.RawMessage `json:"repos"`
}

type fleetEntryDoc struct {
	Path    json.RawMessage `json:"path"`
	Enabled json.RawMessage `json:"enabled"`
	Note    json.RawMessage `json:"note"`
}

// fleetDecodeObject decodes ONE JSON value strictly: unknown fields are
// refused, and anything after the value (a trailing token or document) is
// refused too.
func fleetDecodeObject(raw []byte, dst interface{}) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing data after the JSON document")
	}
	return nil
}

// parseFleetAllowlist validates the raw allowlist bytes and returns the
// entries in file order. Nothing here touches the filesystem.
func parseFleetAllowlist(raw []byte) ([]fleetAllowlistEntry, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("the file is empty")
	}
	if trimmed[0] != '{' {
		return nil, errors.New("the document must be a JSON object, not null")
	}
	var doc fleetAllowlistDoc
	if err := fleetDecodeObject(trimmed, &doc); err != nil {
		return nil, err
	}
	if len(doc.Version) == 0 {
		return nil, errors.New(`"version" is required and must be 1`)
	}
	if v := string(bytes.TrimSpace(doc.Version)); v != "1" {
		return nil, fmt.Errorf(`"version" must be 1 (the only known version), got %s`, v)
	}
	repos := bytes.TrimSpace(doc.Repos)
	if len(repos) == 0 {
		return nil, errors.New(`"repos" is required and must be an array (it may be empty)`)
	}
	if repos[0] != '[' {
		return nil, errors.New(`"repos" must be an array (it may be empty), not null`)
	}
	var elems []json.RawMessage
	if err := json.Unmarshal(repos, &elems); err != nil {
		return nil, errors.New(`"repos" must be an array of objects`)
	}
	entries := make([]fleetAllowlistEntry, 0, len(elems))
	for i, elem := range elems {
		e := bytes.TrimSpace(elem)
		if len(e) == 0 || e[0] != '{' {
			return nil, fmt.Errorf("repos[%d] must be an object with a \"path\" (not null, a string, or a number)", i)
		}
		var d fleetEntryDoc
		if err := fleetDecodeObject(e, &d); err != nil {
			return nil, fmt.Errorf("repos[%d]: %w", i, err)
		}
		if len(d.Path) == 0 {
			return nil, fmt.Errorf("repos[%d]: \"path\" is required", i)
		}
		var path string
		if err := fleetDecodeString(d.Path, &path); err != nil {
			return nil, fmt.Errorf("repos[%d]: \"path\": %w", i, err)
		}
		p := strings.TrimSpace(path)
		if p == "" {
			return nil, fmt.Errorf("repos[%d]: \"path\" must not be empty", i)
		}
		if strings.ContainsRune(p, 0) {
			return nil, fmt.Errorf("repos[%d]: \"path\" must not contain a NUL byte", i)
		}
		enabled := true
		switch {
		case len(d.Enabled) == 0:
		case bytes.Equal(d.Enabled, []byte("true")):
		case bytes.Equal(d.Enabled, []byte("false")):
			enabled = false
		default:
			return nil, fmt.Errorf("repos[%d]: \"enabled\" must be true or false (or omitted), got %s", i, d.Enabled)
		}
		var note string
		if len(d.Note) > 0 {
			if err := fleetDecodeString(d.Note, &note); err != nil {
				return nil, fmt.Errorf("repos[%d]: \"note\": %w", i, err)
			}
		}
		entries = append(entries, fleetAllowlistEntry{Path: p, Note: note, Enabled: enabled})
	}
	return entries, nil
}

// fleetDecodeString decodes a JSON string, refusing null and other types.
func fleetDecodeString(raw json.RawMessage, dst *string) error {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return errors.New("must be a string, not null")
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return errors.New("must be a string")
	}
	return nil
}

// resolve turns one raw allowlist path into an absolute, cleaned path:
//
//	~/...            $HOME via os.UserHomeDir, then cleaned (~other refused)
//	/abs             as given, cleaned
//	relative         against the DIRECTORY of the allowlist file
//
// No environment variable, glob, or backtick is ever expanded.
func (a *fleetAllowlist) resolve(raw string) (string, error) {
	switch {
	case raw == "~" || strings.HasPrefix(raw, "~/"):
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve %q: %s", raw, fleetCause(err))
		}
		return filepath.Join(home, strings.TrimPrefix(raw, "~")), nil
	case strings.HasPrefix(raw, "~"):
		return "", fmt.Errorf("resolve %q: only ~/ is supported (a ~user home is not)", raw)
	case filepath.IsAbs(raw):
		return filepath.Clean(raw), nil
	default:
		return filepath.Clean(filepath.Join(a.Dir, raw)), nil
	}
}

// selectOnly returns the indexes of the entries the run set holds: every
// entry when only is empty, else exactly the entries a value selects. A value
// selects an entry when it equals the raw allowlist path, or when the value
// resolved as an allowlist path (~/..., relative to the allowlist directory)
// equals the entry's resolved path, or when it resolved against the current
// directory equals the entry's resolved path. An unmatched value is an error
// raised before any repository is touched.
func (a *fleetAllowlist) selectOnly(only []string) ([]int, error) {
	if len(only) == 0 {
		all := make([]int, len(a.Repos))
		for i := range a.Repos {
			all[i] = i
		}
		return all, nil
	}
	matched := make(map[int]bool, len(a.Repos))
	for _, v := range only {
		hits := make(map[int]bool)
		for i := range a.Repos {
			e := &a.Repos[i]
			if v == e.Path {
				hits[i] = true
				continue
			}
			if r, err := a.resolve(v); err == nil && r == e.Resolved {
				hits[i] = true
				continue
			}
			if abs, aerr := filepath.Abs(v); aerr == nil && abs == e.Resolved {
				hits[i] = true
			}
		}
		if len(hits) == 0 {
			return nil, fmt.Errorf("fleet: --only %q matches no entry of the allowlist %s; nothing was touched", v, a.Display)
		}
		for i := range hits {
			matched[i] = true
		}
	}
	selected := make([]int, 0, len(matched))
	for i := range a.Repos {
		if matched[i] {
			selected = append(selected, i)
		}
	}
	return selected, nil
}

// --- compatibility inspection (read-only) --------------------------------------

// fleetCompat is the read-only compatibility report of one repository.
type fleetCompat struct {
	state      string // fleetCompat* token
	reason     string
	refusal    bool // the failure is a known refusal (non-regular profile), not a hard failure
	rosterCap  string
	rosterMode string
	version    string
}

// fleetInspectRepo inspects root without rendering and without writing.
// Every reader here is inspect-first (Lstat before open), so an entry that is
// not a regular file at the profile or the lineage record is named and never
// opened.
func fleetInspectRepo(root string) fleetCompat {
	c := fleetCompat{state: fleetCompatOK, rosterCap: "-", rosterMode: "-", version: "-"}
	info, err := os.Stat(root)
	switch {
	case err != nil && errors.Is(err, fs.ErrNotExist):
		c.state = fleetCompatMissing
		c.reason = "the directory does not exist"
		return c
	case err != nil:
		c.state = fleetCompatNotDir
		c.reason = "the path cannot be inspected: " + fleetCause(err)
		return c
	case !info.IsDir():
		c.state = fleetCompatNotDir
		c.reason = "the path is " + fileKind(info) + ", not a directory"
		return c
	}

	prof := readLiveProfile(root)
	switch prof.state {
	case liveEntryAbsent:
		c.state = fleetCompatUninitialized
		c.reason = fmt.Sprintf("no harness profile at %s (the fleet never adopts or scaffolds a repository; run `vh-agent-harness install` there first)", harnessProfileName)
		return c
	case liveEntryNotRegular:
		c.state = fleetCompatInvalidProfile
		c.refusal = true
		c.reason = profileRefusal(prof).Error()
		return c
	case liveEntryUnreadable:
		c.state = fleetCompatInvalidProfile
		c.reason = fmt.Sprintf("%s exists but cannot be read: %s", harnessProfileName, fleetCause(prof.err))
		return c
	}
	if ferrs := (schema.HarnessProfile{}).Validate(prof.bytes); len(ferrs) > 0 {
		c.state = fleetCompatInvalidProfile
		c.reason = harnessProfileName + " is invalid: " + fieldErrs(ferrs)
		return c
	}
	mode, modeSet, err := readReviewRosterModeWithBootstrap(root, nil)
	if err != nil {
		c.state = fleetCompatInvalidProfile
		c.refusal = errors.Is(err, errNonRegularProfile)
		c.reason = err.Error()
		return c
	}
	_, _, _, selected, err := resolveCapabilityAnswers(root, nil)
	if err != nil {
		c.state = fleetCompatInvalidProfile
		c.refusal = errors.Is(err, errNonRegularProfile)
		c.reason = err.Error()
		return c
	}
	if selected.Has(resolver.CapabilityReviewRoster) {
		c.rosterCap = "yes"
		if modeSet {
			c.rosterMode = string(mode)
		} else {
			c.rosterMode = "unset"
		}
	} else {
		c.rosterCap = "no"
	}

	// The lineage record supplies the version marker (best effort). It is the
	// ONE record the update path reads with a plain read (not through the
	// inspect-first reader), so an entry that is not a regular file there is
	// named here and the update is never driven into it.
	lin := readLiveEntry(root, lineageRelPath)
	switch lin.state {
	case liveEntryRegular:
		if rec, lerr := lineage.Read(root); lerr == nil && rec != nil && rec.Template.Ref != "" {
			c.version = rec.Template.Ref
		} else {
			c.version = "unreadable"
		}
	case liveEntryAbsent:
		c.version = "none"
	default:
		c.state = fleetCompatNonRegularLineage
		c.version = "unreadable"
		c.reason = fmt.Sprintf("%s is %s, not a regular file; the update path reads the lineage record with a plain read, so the fleet does not run the update here. Remove or move the entry aside by hand, then re-run", lineageRelPath, lin.kind())
		return c
	}

	if fr := checkCorpusFreshness(root); fr.status == freshnessDiffers || fr.status == freshnessError {
		c.state = fleetCompatStaleSourceCheckout
		c.reason = fleetStaleReason(fr)
	}
	return c
}

// lineageRelPath is the repo-relative lineage record path.
var lineageRelPath = filepath.ToSlash(filepath.Join(lineage.DirName, lineage.FileName))

// fleetStaleReason names the stale source-checkout state and its remedy.
func fleetStaleReason(fr freshnessResult) string {
	verb := "differs from"
	if fr.status == freshnessError {
		verb = "could not be compared against"
	}
	return fmt.Sprintf("source checkout: the binary's embedded corpus %s the checkout's templates/core (%s); run `make update` there (the Makefile target rebuilds the binary first)", verb, fr.detail)
}

// --- per-repo results ----------------------------------------------------------

// fleetRepoResult is the per-repo outcome of one verb. Path is the RAW
// allowlist spelling of the repository (never a resolved absolute path, which
// may sit under the operator's home directory); the resolved path is used
// internally only.
type fleetRepoResult struct {
	Path     string
	Status   string // list: the compat state; preview/apply: the status
	State    string
	Restart  string
	Outcomes string
	Reason   string
	Note     string

	RosterCap  string
	RosterMode string
	Version    string
	Triggers   []string
	Proposals  string
	// Rejected names, each with its rule, the {file:} references of the live
	// opencode.jsonc that would leave the repository and were therefore
	// neither read nor created (fileRefRel).
	Rejected []string

	// verbosePreview / verboseApply are the update path's captured reports
	// for the preview and the live-apply phases, printed (indented, labelled
	// by phase) under the repository's lines only with --verbose.
	verbosePreview string
	verboseApply   string
}

// fleetSkipped is the result of a disabled entry: no disk I/O.
func fleetSkipped(e *fleetAllowlistEntry) *fleetRepoResult {
	return &fleetRepoResult{
		Path:    e.Path,
		Status:  fleetStatusSkipped,
		Restart: "-",
		Reason:  "disabled in allowlist",
		Note:    e.Note,
	}
}

// fleetHeader names the repository on stdout right before its update work, so
// any warning the update path writes to os.Stderr stays attributable in a
// multi-repo run. display is the raw allowlist spelling.
func fleetHeader(out io.Writer, phase, display string) {
	fmt.Fprintf(out, "fleet: === %s [%s] ===\n", display, phase)
}

// fleetErrResult classifies an update-path error as a known refusal or a
// failure and records the error as the reason (the update path's own
// messages already carry the remedy). triggers lists the restart-relevant
// paths whose bytes changed before the error: a run can fail AFTER live
// writes landed, and such a repository still needs its restart. root is the
// resolved repository path to mask out of the reason (it may sit under the
// operator's home directory); "" masks nothing.
func fleetErrResult(display, root string, err error, triggers []string) *fleetRepoResult {
	status := fleetStatusFailed
	if fleetIsRefusal(err) {
		status = fleetStatusRefused
	}
	res := &fleetRepoResult{Path: display, Status: status, Restart: "-", Reason: fleetMaskRoot(err.Error(), root, display)}
	if len(triggers) > 0 {
		res.Restart = fleetRestartRequired
		res.Triggers = triggers
		res.Reason += "\nlive writes landed before this error; restart OpenCode in this repository to pick them up"
	}
	return res
}

// fleetIsRefusal reports whether err is one of the update path's KNOWN
// refusals — a deliberate zero-write refusal that carries its remedy: the
// destination preflight, the project-input inspection (a project input that
// is not a regular file), the cohort-link refusal, a non-regular profile
// entry, a roster render error, or an ownership override the raise-only rule
// rejected (a downgrade, an unknown path, a class that is not
// hand-overridable, or an invalid class). Everything else is a failure.
func fleetIsRefusal(err error) bool {
	if errors.Is(err, errApplyDestinationRefusal) || errors.Is(err, errCohortRefusal) ||
		errors.Is(err, errNonRegularInput) || errors.Is(err, errNonRegularProfile) || asRosterRenderError(err) {
		return true
	}
	var de *ownership.DowngradeError
	var ice *ownership.InvalidClassError
	return errors.As(err, &de) || errors.As(err, &ice) ||
		ownership.IsUnknownPathError(err) || ownership.IsNotHandOverridableError(err)
}

// fleetAllowlistPathDisplay is the masked display form of the allowlist location
// ($XDG_CONFIG_HOME/... or ~/.config/...; never a raw home directory). Used
// by the guide's next steps, which have no allowlist at hand.
func fleetAllowlistPathDisplay() string {
	p, err := resolver.UserConfigFilePath(resolver.UserFleetFileName)
	if err != nil {
		return "$XDG_CONFIG_HOME/" + resolver.UserHarnessConfigDir + "/" + resolver.UserFleetFileName
	}
	return resolver.UserConfigDisplayPath(p)
}

// --- the verbs -----------------------------------------------------------------

func runFleetList(cmd *cobra.Command, fl *fleetFlags) error {
	return runFleetVerb(cmd, fleetVerbList, fl)
}
func runFleetPreview(cmd *cobra.Command, fl *fleetFlags) error {
	return runFleetVerb(cmd, fleetVerbPreview, fl)
}
func runFleetApply(cmd *cobra.Command, fl *fleetFlags) error {
	return runFleetVerb(cmd, fleetVerbApply, fl)
}

// runFleetVerb is the ONE sequential loop behind the three verbs. Nothing in
// it runs in parallel and nothing runs outside the selected allowlist
// entries; a per-repo line is emitted as soon as the repo is done. Every
// repository is named on stdout by its RAW allowlist spelling; the resolved
// path stays internal.
func runFleetVerb(cmd *cobra.Command, verb string, fl *fleetFlags) error {
	out := cmd.OutOrStdout()
	errOut := cmd.ErrOrStderr()
	if fl.keepGoing && fl.failFast {
		return errors.New("fleet: --keep-going and --fail-fast are mutually exclusive (keep-going is the default; pass --fail-fast alone to stop at the first refused, failed, or incomplete repository)")
	}
	allow, err := loadFleetAllowlist()
	if err != nil {
		if errors.Is(err, errFleetAllowlistAbsent) && allow != nil {
			fmt.Fprintf(out, "fleet: no allowlist found at %s\n", allow.Display)
			fmt.Fprintln(out, "fleet: the harness never creates this file; create it by hand with this shape (an absolute path, ~/..., or a path relative to the allowlist's directory; $VARS and globs are never expanded):")
			fmt.Fprintln(out, fleetAllowlistTemplate)
			return errSilent{}
		}
		return err
	}
	selected, err := allow.selectOnly(fl.only)
	if err != nil {
		return err
	}

	counts := map[string]int{}
	var results []*fleetRepoResult
	stopped := false
	for _, idx := range selected {
		e := &allow.Repos[idx]
		var res *fleetRepoResult
		switch {
		case !e.Enabled:
			// Step 1 — a disabled entry is skipped without touching disk.
			res = fleetSkipped(e)
			if verb == fleetVerbList {
				res.State = fleetStateExcluded
			}
		case verb == fleetVerbList:
			res = fleetListRepo(e)
		default:
			res = fleetRunRepo(verb, e, out, errOut, fl.verbose)
			res.Note = e.Note
		}
		results = append(results, res)
		counts[fleetCountKey(verb, res)]++
		fleetWriteResult(out, verb, res)
		if fl.failFast && fleetStopsRun(res) {
			stopped = true
			break
		}
	}
	if stopped {
		fmt.Fprintf(out, "fleet %s: stopped at the first refused, failed, or incomplete repository (--fail-fast); %d of %d selected repos not processed.\n",
			verb, len(selected)-len(results), len(selected))
	}
	fleetWriteSummary(out, verb, counts, len(selected))
	if verb == fleetVerbApply {
		fleetWriteRestartGuidance(out, results)
	}
	if fleetAggregateFailure(verb, counts) {
		return errSilent{}
	}
	return nil
}

// fleetListRepo is `fleet list` on one enabled entry: the read-only
// compatibility inspection.
func fleetListRepo(e *fleetAllowlistEntry) *fleetRepoResult {
	c := fleetInspectRepo(e.Resolved)
	return &fleetRepoResult{
		Path:       e.Path,
		State:      fleetStateEnabled,
		Status:     c.state,
		Reason:     fleetMaskRoot(c.reason, e.Resolved, e.Path),
		RosterCap:  c.rosterCap,
		RosterMode: c.rosterMode,
		Version:    c.version,
		Note:       e.Note,
	}
}

// fleetRunRepo is `fleet preview` / `fleet apply` on one enabled entry, in
// the per-repo sequence: compatibility → stale-corpus check → snapshot
// (apply) → in-process preview → live apply (apply) → restart detection.
// verb is fleetVerbPreview or fleetVerbApply; errOut receives the update
// path's non-refusing diagnostics (what it would otherwise write to stderr).
//
// The preview's would-change and restart=likely are computed over two things
// and nothing else: the paths the seam's dry-run plan says the apply writes,
// and the agent-model selectors the update would seed (what its dry-run
// returns). The writes the update makes after the seam apply from bytes only
// the live run derives — the composed AGENTS.md, the context documents — are
// not predicted. So the preview's restart hint covers what it covers and is
// no promise about the apply: the apply decides on the bytes that really
// changed, and a repository whose only change is a recomposition or a
// context document previews restart=no where the apply reports
// restart=required (an OpenCode input references that path). The status
// differs in that direction too, and in one more: the plan counts an armed
// merge whose bytes equal the live file as a write, so a steady repository
// previews as would-change and applies as unchanged.
//
// The post-apply snapshot is taken on EVERY live-apply outcome, errors
// included: a failure after live writes landed must still report the restart
// those writes require.
func fleetRunRepo(verb string, e *fleetAllowlistEntry, out, errOut io.Writer, verbose bool) *fleetRepoResult {
	root, display := e.Resolved, e.Path
	c := fleetInspectRepo(root)
	stalePreview := c.state == fleetCompatStaleSourceCheckout && verb == fleetVerbPreview
	if c.state != fleetCompatOK && !stalePreview {
		// Step 2/3 — a missing or non-directory target, an uninitialized or
		// invalid profile, a blocked lineage record, or (on apply) a stale
		// source checkout never reaches the update path.
		status := fleetStatusFailed
		if c.refusal || c.state == fleetCompatStaleSourceCheckout {
			status = fleetStatusRefused
		}
		return &fleetRepoResult{Path: display, Status: status, Restart: "-", Reason: c.state + ": " + fleetMaskRoot(c.reason, root, display)}
	}
	if stalePreview {
		fmt.Fprintf(out, "fleet: warning: %s: stale-source-checkout — this preview represents the BINARY's embedded corpus, NOT what a rebuilt binary would render; run `make update` there instead (%s)\n", display, fleetMaskRoot(c.reason, root, display))
	}

	// The live opencode.jsonc's {file:} references, collected ONCE before
	// any update work. A reference that would leave the repository (an
	// absolute path, a ".." segment, a parent that is a symbolic link to a
	// location outside it) is REFUSED by fileRefRel: it is named in the
	// result and never read — not by the snapshot below, not by anything
	// downstream — and the update path's seeder never creates it.
	var pre fleetSnapshot
	refs, rejected := fleetFileRefs(root)
	if verb == fleetVerbApply {
		// Step 4 — snapshot (inspect-first) before any update work: the
		// restart-relevant paths plus every path the update path may write
		// without reporting it (updatePostApplyPaths), so a clean rerun can
		// prove those bytes did not change either.
		postPaths, postRejected := updatePostApplyPaths(root)
		rejected = fleetSortedUnique(fleetUnion(rejected, postRejected))
		pre = fleetTakeSnapshot(root, fleetUnion([]string{fleetOpencodeConfig, resolver.RosterArtifactRelPath}, refs, postPaths))
	}

	// Step 5 — the in-process preview: the SAME code path `update --dry-run`
	// runs. The update path's stdout report is captured (printed only with
	// --verbose); its cohort diagnostic is captured too, so a live refusal
	// the dry-run merely announces can be classified here (a dry-run would-
	// refuse is a refusal for the fleet, not a preview that exits 0).
	fleetHeader(out, fleetVerbPreview, display)
	var buf, diag bytes.Buffer
	report, wouldSeed, err := executeRepoUpdate(repoUpdateOptions{Target: root, Out: &buf, DryRun: true, CohortDiagOut: &diag})
	previewReport := ""
	if verbose {
		previewReport = fleetMaskRoot(buf.String(), root, display)
	}
	if refusal := fleetWouldRefuse(diag.String()); err == nil && refusal != "" {
		res := fleetErrResult(display, root, fmt.Errorf("%s: %w", refusal, errCohortRefusal), nil)
		res.verbosePreview = previewReport
		res.Rejected = rejected
		return res
	}
	if err != nil {
		fmt.Fprint(errOut, diag.String())
		res := fleetErrResult(display, root, err, nil)
		res.Rejected = rejected
		return res
	}
	// A non-refusing diagnostic (the warn side): forward it verbatim, as the
	// update path would have written it to stderr itself.
	fmt.Fprint(errOut, diag.String())
	// What the preview covers: the paths the seam's plan reports, plus the
	// agent-model selectors the update's dry-run says the seeder would
	// create (the dry-run report stops before that step). would-change and
	// the preview's restart hint are decided on this set alone; the composed
	// AGENTS.md and the context documents are written after the seam apply
	// from bytes only the live run derives, and are not predicted here (the
	// apply accounts for them by bytes — see fleetRunRepo).
	written := fleetUnion(fleetWrittenPaths(report), wouldSeed)
	res := &fleetRepoResult{
		Path:           display,
		Outcomes:       fleetOutcomesSummary(report),
		Proposals:      summarizeProposals(report.Proposals),
		Rejected:       rejected,
		verbosePreview: previewReport,
	}
	if verb == fleetVerbPreview {
		res.Status = fleetStatusUnchanged
		if len(written) > 0 {
			res.Status = fleetStatusWouldChange
		}
		res.Restart = fleetRestartNo
		if triggers := fleetRestartTriggers(written, refs); len(triggers) > 0 {
			res.Restart = fleetRestartLikely
			res.Triggers = triggers
		}
		return res
	}

	// Step 6 — live apply, only after a clean preview. The dry-run wrote
	// nothing, so the pre-snapshot is extended (still pre-apply) with every
	// path the preview says will be written: updated vs unchanged is judged
	// on the ACTUAL byte changes of every tracked path, so a clean rerun
	// reports unchanged.
	pre = fleetTakeSnapshot(root, fleetUnion(fleetSnapshotKeys(pre), written))
	fleetHeader(out, fleetVerbApply, display)
	buf.Reset()
	diag.Reset()
	live, post, err := executeRepoUpdate(repoUpdateOptions{Target: root, Out: &buf, CohortDiagOut: &diag})
	// The live run's diagnostic (a refusal's full contract, or a warn-side
	// block) is forwarded verbatim: the error text refers to it as "above".
	fmt.Fprint(errOut, diag.String())
	// The live report is nil when the seam failed BEFORE any write, and the
	// PARTIAL report when it failed after some writes landed (the origin
	// store or the lineage record could not be persisted). Every consumer
	// below is nil-safe: nil reads as "the apply planned nothing", and the
	// accounting still covers the pre-snapshot and the preview's written
	// paths, so a post-write failure is reported with the restart its
	// writes require instead of a panic.
	if live != nil {
		res.Outcomes = fleetOutcomesSummary(live)
		res.Proposals = summarizeProposals(live.Proposals)
	}

	// Step 7 — post-apply accounting on EVERY outcome (errors included).
	// Tracked paths: the pre-snapshot set, the paths the live apply reports
	// written, the paths the update path wrote after the seam apply, and the
	// union of pre- and post-apply {file:} references. A path absent from
	// the pre-snapshot counts as changed (its prior state is unknown).
	refsPost, _ := fleetFileRefs(root)
	tracked := fleetUnion(fleetSnapshotKeys(pre), fleetWrittenPaths(live), post,
		[]string{fleetOpencodeConfig, resolver.RosterArtifactRelPath}, refs, refsPost)
	changed := fleetChangedPaths(root, tracked, pre)
	triggers := fleetRestartTriggers(changed, refsPost)
	if live != nil && updateTouchedSkills(live.Outcomes) {
		// A skill the update path reports written is a restart trigger even
		// when its bytes compare equal (opencode caches the skill list per
		// process; a written skill is the safe direction).
		for _, o := range live.Outcomes {
			if o.WriteState == substrate.WriteSucceeded && strings.HasPrefix(o.Path, fleetSkillsPrefix) {
				triggers = append(triggers, o.Path)
			}
		}
	}
	triggers = fleetSortedUnique(triggers)

	switch {
	case err != nil:
		// The preview's captured report stays attached: with --verbose the
		// operator reads what was planned next to what failed. So do the
		// partial live report's outcomes and proposals (set above from
		// `live`, when it is non-nil): a failure after live writes landed
		// reports the writes that DID land.
		failed := fleetErrResult(display, root, err, triggers)
		failed.verbosePreview = previewReport
		failed.Rejected = rejected
		failed.Outcomes, failed.Proposals = res.Outcomes, res.Proposals
		res = failed
	case !live.GenerationFullyApplied:
		res.Status = fleetStatusIncomplete
		res.Reason = "one or more live writes failed; lineage was NOT advanced (the prior lineage is the standing authority). Fix the failing write and re-run"
	case len(changed) > 0:
		res.Status = fleetStatusUpdated
	default:
		res.Status = fleetStatusUnchanged
	}
	res.Restart = fleetRestartNo
	if len(triggers) > 0 {
		res.Restart = fleetRestartRequired
		res.Triggers = triggers
	}
	if verbose {
		res.verboseApply = fleetMaskRoot(buf.String(), root, display)
	}
	return res
}

// fleetWouldRefuseMark is the headline the update path prints when its
// dry-run previews a live cohort-link refusal. It IS the cohort writer's own
// constant (cohortWouldRefuseHeadline, cohort.go), so the coupling is
// compile-time: the writer cannot reword the headline without this classifier
// following. The fleet matches that line in the captured diagnostic.
const fleetWouldRefuseMark = cohortWouldRefuseHeadline

// fleetWouldRefuse classifies a captured cohort diagnostic: when the update
// path's dry-run announced that the LIVE update would refuse, it returns the
// reason the fleet reports instead of a would-change preview — the fleet has
// no --allow-broken-cohort override, so a live refusal is a refusal here.
// It returns "" when the diagnostic carries no would-refuse.
func fleetWouldRefuse(diag string) string {
	if !strings.Contains(diag, fleetWouldRefuseMark) {
		return ""
	}
	return "the update path would refuse this repository on a live run (cohort-link refusal; the fleet has no --allow-broken-cohort override — run `vh-agent-harness update --target <repo>` there to read the full diagnostic and decide):\n" +
		strings.TrimRight(diag, "\n")
}

// fleetMaskRoot keeps the resolved repository root out of fleet output (it
// may sit under the operator's home directory, and a ~-spelled allowlist
// entry must never disclose it): each WHOLE-path occurrence of root in text
// is replaced by the raw allowlist spelling. It is applied to every text a
// result can carry — a failure reason, a stale-source detail, the update
// path's captured report under --verbose. root == "" (or equal to the
// display) returns text unchanged.
func fleetMaskRoot(text, root, display string) string {
	if root == "" || root == display || display == "" {
		return text
	}
	var b strings.Builder
	for {
		i := strings.Index(text, root)
		if i < 0 {
			break
		}
		end := i + len(root)
		// A whole path ends at the end of the text or at a boundary (a
		// separator, whitespace, or a closing quote/bracket); a longer name
		// merely prefixed by root (root+"-backup") is left alone.
		if end < len(text) && !fleetPathBoundary(text[end:]) {
			b.WriteString(text[:end])
			text = text[end:]
			continue
		}
		b.WriteString(text[:i])
		b.WriteString(display)
		text = text[end:]
	}
	b.WriteString(text)
	return b.String()
}

// fleetPathBoundary reports whether rest starts with a path boundary: the
// path separator, whitespace, or a closing quote, bracket, or parenthesis.
func fleetPathBoundary(rest string) bool {
	if strings.HasPrefix(rest, string(filepath.Separator)) {
		return true
	}
	for _, r := range rest { // the first rune only
		return unicode.IsSpace(r) || strings.ContainsRune("\"'`)]},;", r)
	}
	return true // rest is empty: the path ends at the end of the text
}

func fleetCountKey(verb string, res *fleetRepoResult) string {
	if res.Status == fleetStatusSkipped {
		return fleetStatusSkipped
	}
	if verb == fleetVerbList {
		if res.Status == fleetCompatOK {
			return "ok"
		}
		return "incompatible"
	}
	return res.Status
}

// fleetStopsRun reports whether --fail-fast stops at this result.
func fleetStopsRun(res *fleetRepoResult) bool {
	switch res.Status {
	case fleetStatusRefused, fleetStatusFailed, fleetStatusIncomplete:
		return true
	}
	return false
}

// fleetAggregateFailure reports whether the run as a whole is non-success.
func fleetAggregateFailure(verb string, counts map[string]int) bool {
	return counts[fleetStatusRefused]+counts[fleetStatusFailed]+counts[fleetStatusIncomplete]+counts["incompatible"] > 0
}

// --- snapshots and restart detection ------------------------------------------

// fleetSnapshot maps a repo-relative (slash) path to a digest marker:
// "absent", the sha256 of a regular file's bytes, or a kind marker for an
// entry that is not a regular file (it is never opened).
type fleetSnapshot map[string]string

func fleetTakeSnapshot(root string, rels []string) fleetSnapshot {
	snap := make(fleetSnapshot, len(rels))
	for _, rel := range rels {
		snap[rel] = fleetDigestEntry(root, rel)
	}
	return snap
}

// fleetDigestEntry inspects first and digests only a regular file.
func fleetDigestEntry(root, rel string) string {
	e := readLiveEntry(root, rel)
	switch e.state {
	case liveEntryAbsent:
		return "absent"
	case liveEntryRegular:
		sum := sha256.Sum256(e.bytes)
		return hex.EncodeToString(sum[:])
	case liveEntryNotRegular:
		return "not-regular:" + e.kind()
	default:
		return "unreadable:" + fleetCause(e.err)
	}
}

func fleetSnapshotKeys(s fleetSnapshot) []string {
	keys := make([]string, 0, len(s))
	for k := range s {
		keys = append(keys, k)
	}
	return keys
}

// fleetFileRefs returns, sorted, every repo-relative {file:...} target the
// live opencode.jsonc references (the same matcher doctor uses) that stays
// inside the repository. A reference that would leave it is REFUSED by the
// shared validator (fileRefRel) — an absolute path, a ".." segment, or a
// parent that is a symbolic link to a location outside the repository — and
// is returned in the second list, each with its rule, for the repository's
// lines. A
// refused reference is not followed: nothing downstream reads or snapshots
// it, and the update path's seeder never creates it.
func fleetFileRefs(root string) (refs, rejected []string) {
	e := readLiveEntry(root, fleetOpencodeConfig)
	if e.state != liveEntryRegular {
		return nil, nil
	}
	seen := map[string]bool{}
	for _, m := range configRefRe.FindAllSubmatch(e.bytes, -1) {
		raw := string(m[1])
		if seen[raw] {
			continue
		}
		seen[raw] = true
		rel, refusal, isRef := fileRefRel(root, raw, "")
		switch {
		case !isRef:
			// the literal <name> example (or an empty capture): not a reference
		case refusal != "":
			rejected = append(rejected, fileRefDisplay(raw)+" ("+refusal+")")
		case rel != "":
			refs = append(refs, rel)
		}
	}
	sort.Strings(refs)
	sort.Strings(rejected)
	return refs, rejected
}

// fleetWrittenPaths lists every path the report says the apply writes. A nil
// report (the seam failed before any write) plans nothing.
func fleetWrittenPaths(report *substrate.ApplyReport) []string {
	if report == nil {
		return nil
	}
	var rels []string
	for _, o := range report.Outcomes {
		if fleetWrites(o.Action) {
			rels = append(rels, o.Path)
		}
	}
	return rels
}

// fleetWrites reports whether the action writes the path (managed overwrite,
// project seed, armed merge). Everything else — a noop, a preserved or
// diverged file, a proposal, an ignored local file — writes nothing.
func fleetWrites(a substrate.FileAction) bool {
	return a == substrate.ActionManagedOverwrite || a == substrate.ActionProjectSeeded || a == substrate.ActionArmedMerged
}

// fleetRestartRelevant reports whether writing rel is something a running
// OpenCode session must be restarted to pick up: opencode.jsonc, a
// {file:}-referenced path, the roster artifact, or a skill.
func fleetRestartRelevant(rel string, refs map[string]bool) bool {
	return rel == fleetOpencodeConfig || refs[rel] || rel == resolver.RosterArtifactRelPath || strings.HasPrefix(rel, fleetSkillsPrefix)
}

// fleetRestartTriggers returns the restart-relevant subset of written.
func fleetRestartTriggers(written, refs []string) []string {
	refSet := make(map[string]bool, len(refs))
	for _, r := range refs {
		refSet[r] = true
	}
	var triggers []string
	for _, w := range written {
		if fleetRestartRelevant(w, refSet) {
			triggers = append(triggers, w)
		}
	}
	return fleetSortedUnique(triggers)
}

// fleetChangedPaths returns, sorted, the paths whose current digest differs
// from the pre-apply snapshot. A path absent from the snapshot counts as
// changed: its prior state is unknown, and a restart is the safe direction.
func fleetChangedPaths(root string, rels []string, pre fleetSnapshot) []string {
	var changed []string
	for _, rel := range rels {
		if fleetDigestEntry(root, rel) != pre[rel] {
			changed = append(changed, rel)
		}
	}
	return fleetSortedUnique(changed)
}

func fleetOutcomesSummary(report *substrate.ApplyReport) string {
	return strings.TrimPrefix(summarizeOutcomes(report.Outcomes), "outcomes: ")
}

func fleetUnion(groups ...[]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, g := range groups {
		for _, s := range g {
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	return out
}

func fleetSortedUnique(in []string) []string {
	seen := make(map[string]bool, len(in))
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// --- output --------------------------------------------------------------------

// fleetWriteResult prints one REPO line (plus its reason / note / proposal
// lines, and under --verbose the update path's captured report) as soon as
// the repository is done.
func fleetWriteResult(out io.Writer, verb string, r *fleetRepoResult) {
	if verb == fleetVerbList {
		fmt.Fprintf(out, "REPO  %s  state=%s", r.Path, r.State)
		if r.State == fleetStateEnabled {
			fmt.Fprintf(out, "  compat=%s  roster_cap=%s  roster_mode=%s  version=%s", r.Status, r.RosterCap, r.RosterMode, r.Version)
		}
		fmt.Fprintln(out)
	} else {
		fmt.Fprintf(out, "REPO  %s  status=%s  restart=%s  outcomes=%q\n", r.Path, r.Status, r.Restart, r.Outcomes)
	}
	fleetWriteLabeled(out, "reason", r.Reason)
	fleetWriteLabeled(out, "note", r.Note)
	for _, rej := range r.Rejected {
		fmt.Fprintf(out, "  rejected: %s — not read, not created\n", rej)
	}
	for _, ln := range strings.Split(r.Proposals, "\n") {
		if strings.TrimSpace(ln) != "" {
			fmt.Fprintf(out, "  %s\n", ln)
		}
	}
	// Under --verbose: the update path's captured report(s), labelled by
	// phase (preview = the dry-run plan: preserved and diverged paths with
	// their reasons, orphan-skill guidance; apply = the live report:
	// outcomes, the compiled-roster preview, the lineage line).
	if r.verbosePreview != "" {
		fleetWriteVerbose(out, "preview", r.verbosePreview)
	}
	if r.verboseApply != "" {
		fleetWriteVerbose(out, "apply", r.verboseApply)
	}
}

// fleetWriteVerbose prints one captured update report indented under the
// repository's lines, labelled with the phase it came from.
func fleetWriteVerbose(out io.Writer, phase, text string) {
	fmt.Fprintf(out, "    update-report [%s]:\n", phase)
	for _, ln := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		fmt.Fprintf(out, "      %s\n", ln)
	}
}

// fleetWriteLabeled prints "  <label>: <value>" with continuation lines
// indented under the value (an update-path error carries its remedy on the
// following lines).
func fleetWriteLabeled(out io.Writer, label, value string) {
	if value == "" {
		return
	}
	lines := strings.Split(value, "\n")
	fmt.Fprintf(out, "  %s: %s\n", label, lines[0])
	for _, ln := range lines[1:] {
		fmt.Fprintf(out, "    %s\n", ln)
	}
}

func fleetWriteSummary(out io.Writer, verb string, counts map[string]int, total int) {
	keys := fleetSummaryKeys(verb)
	parts := make([]string, 0, len(keys)+1)
	parts = append(parts, fmt.Sprintf("total=%d", total))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", k, counts[k]))
	}
	fmt.Fprintf(out, "fleet %s summary: %s\n", verb, strings.Join(parts, " "))
}

// fleetSummaryKeys is the fixed counter order of each verb's summary line.
func fleetSummaryKeys(verb string) []string {
	switch verb {
	case fleetVerbList:
		return []string{"ok", "incompatible", fleetStatusSkipped}
	case fleetVerbPreview:
		return []string{fleetStatusWouldChange, fleetStatusUnchanged, fleetStatusSkipped, fleetStatusRefused, fleetStatusFailed, fleetStatusIncomplete}
	default:
		return []string{fleetStatusUpdated, fleetStatusUnchanged, fleetStatusSkipped, fleetStatusRefused, fleetStatusFailed, fleetStatusIncomplete}
	}
}

// fleetWriteRestartGuidance lists the repositories a running OpenCode session
// must be restarted in, with the paths whose bytes changed.
func fleetWriteRestartGuidance(out io.Writer, results []*fleetRepoResult) {
	var need []*fleetRepoResult
	for _, r := range results {
		if r.Restart == fleetRestartRequired {
			need = append(need, r)
		}
	}
	if len(need) == 0 {
		return
	}
	fmt.Fprintln(out, fleetRestartGuidance)
	for _, r := range need {
		fmt.Fprintf(out, "  - %s  (%s)\n", r.Path, strings.Join(r.Triggers, ", "))
	}
}
