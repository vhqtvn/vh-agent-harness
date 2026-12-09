package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/vhqtvn/vh-agent-harness/internal/hooks"
	"github.com/vhqtvn/vh-agent-harness/internal/permission"
	"github.com/vhqtvn/vh-agent-harness/internal/runshape"
	"github.com/vhqtvn/vh-agent-harness/internal/runtime"
)

// execFlags holds the flags for `vh-agent-harness exec`.
type execFlags struct {
	service string
	workdir string
	tty     bool
}

var execFl *execFlags

// execCmd runs a command inside the configured runtime backend AFTER the
// permission gate evaluates it. It replaces the slice-1/2/3 stub.
var execCmd = &cobra.Command{
	Use:   "exec [--service <name>] [--workdir <dir>] [--tty] [--] <cmd> [args...]",
	Short: "Run a command inside the harness runtime",
	// SilenceUsage pins the exec family's contract that a CHILD failure (the
	// wrapped command exited non-zero) is NOT a usage error: cobra must not dump
	// the Usage/Flags block after the "Error: exit status N" line, which
	// previously implied the operator mis-invoked exec when in fact the child
	// simply failed. exec/shell/exec-ro/exec-sandbox all set this for group
	// consistency (defect 3). SilenceErrors is intentionally NOT set here: the
	// exec family returns genuine errors (permission denials, hook failures,
	// child exit errors) that cobra's single "Error:" line should surface.
	SilenceUsage: true,
	Long: `Run a command inside the configured runtime backend (manifest.runtime.backend).

The command is first evaluated by the permission gate (shell-guard); the gate is
wired to the real shell-guard hook (internal/permission.NewShellGuardHook), which
runs the node eval.js bridge against the active permission rules and may allow,
ask, or deny the command before the runtime backend is touched.

By default exec is NON-interactive (docker compose: -T) so output streams
cleanly to stdout — this matches the canonical ` + "`vh-agent-harness exec bash -c '...'`" + `
usage. Pass --tty/-t to allocate a TTY.

Flag parsing STOPS at the first positional (the command), so the command's own
flags pass straight through and you do NOT need ` + "`--`" + `:
   vh-agent-harness exec bash -c 'echo hi'      # -c goes to bash
   vh-agent-harness exec pytest -k mytest       # -k goes to pytest
Put any harness flags (--service/--workdir/--tty) BEFORE the command. Use ` + "`--`" + `
only when the command's FIRST token would otherwise look like a flag:
   vh-agent-harness exec --service dev -- my-cmd

Requires a governing manifest (run ` + "`vh-agent-harness install`" + ` first).`,
	Args: cobra.MinimumNArgs(1),
	RunE: runExec,
}

func init() {
	execFl = &execFlags{}
	// Stop flag parsing at the first positional so the wrapped command's own
	// flags (`bash -c …`, `pytest -k …`, `node --check …`) pass through to it
	// instead of being parsed as exec flags. This makes `--` optional: it is only
	// needed when the command's FIRST token itself looks like a flag. Harness
	// flags must precede the command.
	execCmd.Flags().SetInterspersed(false)
	execCmd.Flags().StringVar(&execFl.service, "service", "", "target service (default: manifest runtime.default_service)")
	execCmd.Flags().StringVarP(&execFl.workdir, "workdir", "w", "", "working directory inside the runtime")
	execCmd.Flags().BoolVarP(&execFl.tty, "tty", "t", false, "allocate a TTY (interactive)")
}

// shellFlags holds the flags for `vh-agent-harness shell`.
type shellFlags struct {
	service string
}

var shellFl *shellFlags

// shellCmd opens an interactive shell in the default (or --service) container.
// Like exec it runs the permission gate first.
var shellCmd = &cobra.Command{
	Use:          "shell [--service <name>]",
	Short:        "Open an interactive shell inside the harness runtime",
	SilenceUsage: true,
	Long: `Open an interactive shell inside the configured runtime backend.

For docker-compose this is ` + "`docker compose exec <service>`" + ` with the host TTY
passed through; for bare it opens the host $SHELL. The command is evaluated by
the permission gate first (the real shell-guard hook, internal/permission.NewShellGuardHook).`,
	Args: cobra.NoArgs,
	RunE: runShell,
}

func init() {
	shellFl = &shellFlags{}
	shellCmd.Flags().StringVar(&shellFl.service, "service", "", "target service (default: manifest runtime.default_service)")
}

// runExec: load manifest -> resolve backend -> pre_exec hook -> evaluate
// permission gate -> exec -> post_exec hook. The gate runs BEFORE the backend is
// touched; on Deny/Ask the backend is never invoked and the process exits non-zero
// with the denial reason. pre_exec/post_exec WRAP the gate+exec (the run-shape spec §5):
// they are gate-checked through the SAME policy pack as the user command, so hooks
// are not a side door around the gate. pre_exec is FailVerb (fires per-invocation,
// use sparingly); post_exec is WarnAndContinue.
func runExec(cmd *cobra.Command, args []string) error {
	be, lm, err := resolveBackend()
	if err != nil {
		return err
	}
	ctx := context.Background()
	if _, err := fireHook(ctx, hooks.Point(runshape.HookPreExec), be.Name(), lm.dir); err != nil {
		return fmt.Errorf("pre_exec hook: %w", err)
	}

	// A1 Go backstop for the F1 bypass: deny a wrapped git mutation routed past
	// a global flag (`vh-agent-harness exec git --no-pager commit`,
	// `exec git -C /x push`, `exec git --git-dir=/x commit`) BEFORE the JS gate
	// runs. args is the BARE payload (cobra already stripped wrapper flags via
	// SetInterspersed(false)). This is defense in depth alongside the A2
	// source-of-truth fix in shell-guard-core.js; it is git-mutation-scoped
	// only (does NOT default-deny regular exec mutations like mkdir/pytest).
	if deny, reason := denyExecGitMutationPayload(args); deny {
		// Surface-at-friction: the git-guard reason already names the
		// sanctioned alternative (commit-gate + committer) and authority, so
		// the footer passes an empty authority pointer (it would otherwise
		// misdirect to the shell-guard forbidden-patterns rules, which never
		// fired — this Go backstop runs BEFORE the JS gate); the footer only
		// reinforces never-auto-retry so the agent does not retry the payload
		// through another route.
		fmt.Fprintln(cmd.ErrOrStderr(), "denied: "+reason+execDenyFooter(""))
		return fmt.Errorf("denied by git mutation guard: %s", reason)
	}

	// The exec gate's read-tool flag guard (rg --pre / --hostname-bin),
	// decided on the REAL payload argv, before the JS gate. This Go guard is
	// the only flag scan for rg at this gate: the shell-guard plugin carries
	// no rg flag rule, and a scan that read the payload as one joined string
	// could mistake an operand such as `-e "x -- y"` for the terminator.
	// Like the git backstop it is rule-scoped, never a default-deny. The
	// reason names the flag, what it runs, the remedy and the authority
	// (docs/ai/shell-execution.md → 'Flag rules for read tools'); no
	// forbidden-patterns rule fired, so the footer passes an empty authority
	// pointer.
	if deny, reason := denyExecReadToolFlagPayload(args); deny {
		fmt.Fprintln(cmd.ErrOrStderr(), "denied: "+reason+execDenyFooter(""))
		return fmt.Errorf("denied by read-tool flag guard: %s", reason)
	}

	// Evaluate the command AS INVOKED — wrapped in `vh-agent-harness exec` — so
	// the shell-guard "harness branch" applies: it trusts the exec boundary and
	// guards the payload via the forbidden-patterns scan + the commit-gate rule.
	// Passing the BARE payload would route it into the raw-command read-only
	// allowlist (grep/cat/ls/…) and falsely deny every mutating command exec
	// exists to run (mkdir, pytest, npm, bash -c …). This mirrors what the
	// OpenCode shell-guard plugin sees for the same invocation.
	gateArgs := append([]string{"vh-agent-harness", "exec"}, args...)
	action, reason, err := evaluateGate(lm.dir, gateArgs)
	if err != nil {
		// Hook itself failed: deny-by-default for safety. Surface-at-friction:
		// the message must say the gate faulted (not that the command was bad),
		// forbid retry/bypass, and point at diagnosis.
		fmt.Fprintln(cmd.ErrOrStderr(), "permission hook error: "+err.Error()+hookErrorFooter())
		return fmt.Errorf("permission hook error: %w", err)
	}
	switch action {
	case permission.Deny:
		// Surface-at-friction (Fix 1): the gate reason explains why; the footer
		// adds never-auto-retry and the sanctioned-alternative authority pointer
		// (the shell-guard forbidden-patterns rule that matched).
		fmt.Fprintln(cmd.ErrOrStderr(), "denied: "+reason+execDenyFooter(shellGuardAuthority))
		return fmt.Errorf("denied by permission hook: %s", reason)
	case permission.Ask:
		// No operator loop in slice 4a -> deny-by-default. Surface-at-friction:
		// forbid auto-retry and name the real resolutions.
		fmt.Fprintln(cmd.ErrOrStderr(), "permission required (ask): "+reason+
			" — no operator loop attached; denying"+askFooter())
		return fmt.Errorf("permission ask (no operator loop): %s", reason)
	case permission.Allow:
		// proceed
	}

	opts := runtime.ExecOpts{
		Interactive: execFl.tty,
		Service:     execFl.service,
		Workdir:     execFl.workdir,
	}
	if err := be.Exec(ctx, args, opts); err != nil {
		// INVARIANT (defer-027): return this error UNWRAPPED. exitCodeFromError
		// (defect-2 exit-code propagation) uses errors.As(*exec.ExitError) to
		// surface the child's real exit code; a non-%w wrap here would hide the
		// *exec.ExitError and silently revert to exit 1. Pinned by
		// TestRunExec_ReturnsBackendErrorUnwrapped.
		return err
	}
	if _, err := fireHook(ctx, hooks.Point(runshape.HookPostExec), be.Name(), lm.dir); err != nil {
		return fmt.Errorf("post_exec hook: %w", err)
	}
	return nil
}

// runShell: load manifest -> resolve backend -> pre_exec hook -> evaluate
// permission gate on the implicit shell invocation -> open interactive shell ->
// post_exec hook. Like exec, the gate runs before the backend; hooks wrap it.
func runShell(cmd *cobra.Command, _ []string) error {
	be, lm, err := resolveBackend()
	if err != nil {
		return err
	}
	ctx := context.Background()
	if _, err := fireHook(ctx, hooks.Point(runshape.HookPreExec), be.Name(), lm.dir); err != nil {
		return fmt.Errorf("pre_exec hook: %w", err)
	}

	// The gate sees the shell intent. cmd is empty (the backend opens its own
	// default shell); we still pass it so the hook can log/inspect the intent.
	// Fork (slice 4b): an empty command makes eval.js return {deny,"empty
	// command"}, so the non-interactive vh-agent-harness shell denies by default until
	// an operator prompt loop is wired. No test breaks (no shell-allows test).
	action, reason, err := evaluateGate(lm.dir, nil)
	if err != nil {
		// Hook itself failed: deny-by-default for safety. Surface-at-friction
		// footer forbids retry/bypass and points at diagnosis.
		fmt.Fprintln(cmd.ErrOrStderr(), "permission hook error: "+err.Error()+hookErrorFooter())
		return fmt.Errorf("permission hook error: %w", err)
	}
	switch action {
	case permission.Deny:
		fmt.Fprintln(cmd.ErrOrStderr(), "denied: "+reason+execDenyFooter(shellGuardAuthority))
		return fmt.Errorf("denied by permission hook: %s", reason)
	case permission.Ask:
		fmt.Fprintln(cmd.ErrOrStderr(), "permission required (ask): "+reason+
			" — no operator loop attached; denying"+askFooter())
		return fmt.Errorf("permission ask (no operator loop): %s", reason)
	case permission.Allow:
		// proceed
	}

	opts := runtime.ExecOpts{
		Interactive: true, // shell is always interactive
		Service:     shellFl.service,
	}
	if err := be.Exec(ctx, nil, opts); err != nil {
		// INVARIANT (defer-027): return this error UNWRAPPED. exitCodeFromError
		// (defect-2 exit-code propagation) uses errors.As(*exec.ExitError) to
		// surface the child's real exit code; a non-%w wrap here would hide the
		// *exec.ExitError and silently revert to exit 1. Pinned by
		// TestRunShell_ReturnsBackendErrorUnwrapped.
		return err
	}
	if _, err := fireHook(ctx, hooks.Point(runshape.HookPostExec), be.Name(), lm.dir); err != nil {
		return fmt.Errorf("post_exec hook: %w", err)
	}
	return nil
}
