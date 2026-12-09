package cli

import "github.com/vhqtvn/vh-agent-harness/internal/execro"

// denyExecReadToolFlagPayload reports whether the bare `exec` payload args
// carry a program-executing flag of a read tool (today: rg's --pre /
// --hostname-bin). It is the exec gate's own flag guard and it runs BEFORE the
// JS gate. It is the only flag scan for rg at this gate — the shell-guard
// plugin carries no rg flag rule — and it reads the REAL argv, so an operand
// that contains ` -- ` (`-e "x -- y"`) is an operand, not the terminator.
//
// It is scoped to execro.ReadToolExecFlagViolation. It does NOT default-deny —
// a write through `vh-agent-harness exec` (find -delete, sort -o, sed -i, a
// git write flag) is what exec exists to run — and it does NOT read a quoted
// `bash -c '…'` payload.
//
// args is the BARE exec payload (e.g. ["rg","--pre=./x.sh","pat"]), NOT
// prefixed with `vh-agent-harness exec`. Returns (true, reason) on a hit and
// (false, "") otherwise. The reason names the flag, what it runs, the remedy
// for searching a flag literal, and the authority.
func denyExecReadToolFlagPayload(args []string) (bool, string) {
	flag, ok := execro.ReadToolExecFlagViolation(args)
	if !ok {
		return false, ""
	}
	return true, "The read-only command `rg` may not carry the flag `" + flag + "`, which " +
		execro.RgExecFlagRationale(flag) + ". " +
		execro.RgFlagLiteralRemedy + " " +
		"See docs/ai/shell-execution.md → \"Flag rules for read tools\". " +
		"(Wrapped `vh-agent-harness exec rg …` payload.)"
}
