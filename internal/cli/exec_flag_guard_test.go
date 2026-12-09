package cli

import (
	"reflect"
	"strings"
	"testing"

	"github.com/vhqtvn/vh-agent-harness/internal/runtime"
)

// TestDenyExecReadToolFlagPayload is the focused unit test for the exec
// gate's read-tool flag guard. It pins that a program-executing rg flag in
// the bare `exec` payload is denied on the REAL argv — including the spelling
// a joined-string scan cannot see, an operand that contains ` -- ` — while
// plain searches, the `--` terminator, and every write that exec exists
// to run pass through (it must NOT default-deny). Every denial names the flag
// and the remedy.
//
// Input is the BARE payload (what cobra hands runExec after stripping wrapper
// flags via SetInterspersed(false)), NOT prefixed with `vh-agent-harness exec`.
func TestDenyExecReadToolFlagPayload(t *testing.T) {
	const remedy = "To search for a flag literal that carries no whitespace, write the pattern after `--`."
	denyCases := []struct {
		name string
		args []string
		flag string // must appear in the denial reason
	}{
		{name: "pre attached", args: []string{"rg", "--pre=./x.sh", "pat", "."}, flag: "--pre"},
		{name: "pre spaced", args: []string{"rg", "--pre", "./x.sh", "pat"}, flag: "--pre"},
		{name: "pre flag alone", args: []string{"rg", "--pre"}, flag: "--pre"},
		{name: "hostname-bin attached", args: []string{"rg", "--hostname-bin=./x.sh", "pat"}, flag: "--hostname-bin"},
		{name: "hostname-bin spaced", args: []string{"rg", "--hostname-bin", "./x.sh", "pat"}, flag: "--hostname-bin"},
		{name: "flag at the end", args: []string{"rg", "-n", "pat", "docs/", "--pre=y"}, flag: "--pre"},
		{name: "separated flag after the pattern", args: []string{"rg", "pat", "docs/", "--hostname-bin", "./x.sh"}, flag: "--hostname-bin"},
		{name: "flag after a boolean long option", args: []string{"rg", "--no-config", "--pre=x", "pat"}, flag: "--pre"},
		// Presence alone is fatal, including the empty value that ripgrep's
		// help reads as "disabled" (a harmless false positive, kept uniform).
		{name: "pre with an empty value", args: []string{"rg", "--pre=", "pat"}, flag: "--pre"},
		// The spelling that motivated the real-argv scan: one argument
		// contains " -- ", which a whitespace re-split would turn into a bare
		// `--` terminator ahead of the real flag.
		{name: "operand containing a terminator then the flag", args: []string{"rg", "-e", "x -- y", "--pre=./x.sh", "f"}, flag: "--pre"},
		// A `--` that ripgrep consumes as the VALUE of the option before it
		// ends nothing: the next word is still read as an option.
		{name: "a -- consumed as the value of -e then the flag", args: []string{"rg", "-e", "--", "--pre=./x.sh", "f"}, flag: "--pre"},
		{name: "a -- consumed as the value of --regexp then the flag", args: []string{"rg", "--regexp", "--", "--hostname-bin=x", "f"}, flag: "--hostname-bin"},
		{name: "a -- consumed as the value of a cluster then the flag", args: []string{"rg", "-ne", "--", "--pre=x", "f"}, flag: "--pre"},
		// Conservative: a denied flag's spelling is denied in an option's
		// value position too (see scanRgExecFlags).
		{name: "flag-shaped pattern after -e", args: []string{"rg", "-e", "--pre=x", "pat"}, flag: "--pre"},
	}
	for _, c := range denyCases {
		c := c
		t.Run("deny/"+c.name, func(t *testing.T) {
			deny, reason := denyExecReadToolFlagPayload(c.args)
			if !deny {
				t.Fatalf("denyExecReadToolFlagPayload(%v) = (false,...); want (true,...)", c.args)
			}
			if !strings.Contains(reason, "`"+c.flag+"`") {
				t.Errorf("reason %q must name the flag %q", reason, c.flag)
			}
			if !strings.Contains(reason, remedy) {
				t.Errorf("reason %q must name the remedy %q", reason, remedy)
			}
			if !strings.Contains(reason, "Flag rules for read tools") {
				t.Errorf("reason %q must name the authority (docs/ai/shell-execution.md)", reason)
			}
			if !strings.Contains(reason, "system's hostname") && c.flag == "--hostname-bin" {
				t.Errorf("reason %q must describe --hostname-bin as ripgrep's help does (the system's hostname)", reason)
			}
		})
	}

	allowCases := []struct {
		name string
		args []string
	}{
		{name: "plain search", args: []string{"rg", "-n", "pat", "docs/"}},
		{name: "pattern with a forbidden-looking token", args: []string{"rg", "-n", "git push", "docs/"}},
		{name: "pre-glob is not pre", args: []string{"rg", "--pre-glob", "*.md", "pat", "."}},
		{name: "no-pre", args: []string{"rg", "--no-pre", "pat", "."}},
		// After a real `--` the flag spelling is an operand, in every form.
		{name: "literal after the terminator", args: []string{"rg", "--", "--pre=x", "file"}},
		{name: "separated literal after the terminator", args: []string{"rg", "--", "--pre", "./x.sh", "file"}},
		{name: "hostname-bin literal after the terminator", args: []string{"rg", "--", "--hostname-bin=./x.sh", "file"}},
		{name: "literal after a real terminator following a no-value option", args: []string{"rg", "-q", "--", "--pre=x", "file"}},
		{name: "literal after a real terminator following the pattern", args: []string{"rg", "-n", "pat", "--", "--pre=x"}},
		{name: "a -- consumed as the value of -e, no flag", args: []string{"rg", "-e", "--", "-c", "README.agent.md"}},
		// A word ripgrep reads as an option's VALUE is an operand: the `--`
		// after it is a real terminator (not a second value-taking option).
		{name: "option-looking word read as a value, then a real terminator", args: []string{"rg", "-e", "-e", "--", "--pre=x", "f"}},
		{name: "terminator after the boolean --null", args: []string{"rg", "--null", "--", "--pre=x", "file"}},
		{name: "operand containing a terminator, no flag", args: []string{"rg", "-e", "x -- y", "pat"}},
		// Writes through exec are what exec exists to run: the find/sort/sed
		// and git write-flag rules are exec-ro-internal.
		{name: "find -delete", args: []string{"find", ".", "-delete"}},
		{name: "sort -o", args: []string{"sort", "-o", "out", "in"}},
		{name: "sed -i", args: []string{"sed", "-n", "-i", "s/a/b/", "f"}},
		{name: "git diff --output", args: []string{"git", "diff", "--output=tmp/o"}},
		// A quoted payload is never read.
		{name: "bash -c payload", args: []string{"bash", "-c", "rg --pre=x pat ."}},
		// The gate reads a DIRECT rg payload only (argv[0] is `rg`): a
		// launcher or a path-spelled binary in front of it is not scanned.
		// Known limits, named in docs/ai/shell-execution.md → "Flag rules for
		// read tools"; exec-ro denies both by default (the leading binary is
		// not in the read-only set).
		{name: "known limit: a launcher in front of rg is not read", args: []string{"env", "rg", "--pre=x", "."}},
		{name: "known limit: a path-spelled rg is not read", args: []string{"./rg", "--pre=x", "."}},
		{name: "empty payload", args: nil},
	}
	for _, c := range allowCases {
		c := c
		t.Run("allow/"+c.name, func(t *testing.T) {
			deny, reason := denyExecReadToolFlagPayload(c.args)
			if deny {
				t.Fatalf("denyExecReadToolFlagPayload(%v) = (true,%q); want (false,\"\") — the backstop must NOT over-deny", c.args, reason)
			}
			if reason != "" {
				t.Errorf("reason = %q; want \"\" for allow cases", reason)
			}
		})
	}
}

// TestExec_ReadToolFlagDenySurfaceAtFriction is the friction-shape test for
// the read-tool flag backstop deny site, the sibling of
// TestExec_GitMutationDenySurfaceAtFriction. allowHook makes the backstop the
// ONLY deny on the path: if it failed to fire, the command would reach the
// allow hook and the backend. The control proves the same operand without the
// flag does reach the backend.
func TestExec_ReadToolFlagDenySurfaceAtFriction(t *testing.T) {
	root := t.TempDir()
	writeFixtureManifest(t, root, "docker_compose", "dev")

	rec := &recordingBackend{name: "docker_compose"}
	runtimeCmdDeps.backendFor = func(*loadedManifest) (runtime.Backend, error) { return rec, nil }
	runtimeCmdDeps.hook = allowHook{}
	defer resetRuntimeDeps(t)

	execFl.service, execFl.workdir, execFl.tty = "", "", false
	runWithCwd(t, root, func() {
		cmd, buf := newOutCmd()
		err := runExec(cmd, []string{"rg", "-e", "x -- y", "--pre=./x.sh", "f"})
		if err == nil {
			t.Fatalf("runExec with a program-executing rg flag: expected error, got nil")
		}
		out := buf.String()
		wantFrictionShape(t, out, "denied:", "--pre")
		if !strings.Contains(out, "do not retry") {
			t.Errorf("never-auto-retry directive missing from message:\n%s", out)
		}
		// The denial names the flag and the remedy (the shared constant's text).
		if !strings.Contains(out, "To search for a flag literal that carries no whitespace, write the pattern after `--`.") {
			t.Errorf("flag-guard denial must name the remedy:\n%s", out)
		}
		if !strings.Contains(err.Error(), "denied by read-tool flag guard") {
			t.Errorf("error must name the read-tool flag guard; got %q", err.Error())
		}
		// Accuracy: no forbidden-patterns rule fired (the backstop runs before
		// the JS gate); the authority is the flag-rules section of
		// docs/ai/shell-execution.md, named in the reason.
		if strings.Contains(out, "forbidden-patterns") {
			t.Errorf("flag-guard footer must not misdirect to forbidden-patterns:\n%s", out)
		}
		if len(rec.log) != 0 {
			t.Errorf("backend reached despite the flag deny: %v", rec.log)
		}

		// Control: the same operand without the flag reaches the backend.
		cmd2, _ := newOutCmd()
		if err := runExec(cmd2, []string{"rg", "-e", "x -- y", "pat"}); err != nil {
			t.Fatalf("runExec with a plain search: unexpected error %v", err)
		}
		if len(rec.log) != 1 {
			t.Errorf("control must reach the backend exactly once; log=%v", rec.log)
		}
	})
}

// TestExec_ReadToolFlagGuardRunsBeforeGate pins the ORDER of the two gates at
// the exec site. The flag guard decides before the permission hook is
// consulted: a denied payload never reaches the JS gate (the recording hook
// is not asked), and the control reaches it with the WRAPPED argv, exactly as
// it would without the flag guard.
func TestExec_ReadToolFlagGuardRunsBeforeGate(t *testing.T) {
	root := t.TempDir()
	writeFixtureManifest(t, root, "docker_compose", "dev")

	rec := &recordingBackend{name: "docker_compose"}
	runtimeCmdDeps.backendFor = func(*loadedManifest) (runtime.Backend, error) { return rec, nil }
	h := &recordingPermHook{}
	runtimeCmdDeps.hook = h
	defer resetRuntimeDeps(t)

	execFl.service, execFl.workdir, execFl.tty = "", "", false
	runWithCwd(t, root, func() {
		cmd, _ := newOutCmd()
		if err := runExec(cmd, []string{"rg", "--pre=./x.sh", "pat"}); err == nil {
			t.Fatalf("runExec with a program-executing rg flag: expected error, got nil")
		}
		if h.got != nil {
			t.Errorf("the JS gate was consulted for a payload the flag guard denies; it saw %v", h.got)
		}
		if len(rec.log) != 0 {
			t.Errorf("backend reached despite the flag deny: %v", rec.log)
		}

		// Control: without the flag the same search reaches the gate, wrapped.
		cmd2, _ := newOutCmd()
		if err := runExec(cmd2, []string{"rg", "-n", "pat"}); err != nil {
			t.Fatalf("runExec with a plain search: unexpected error %v", err)
		}
		want := []string{"vh-agent-harness", "exec", "rg", "-n", "pat"}
		if !reflect.DeepEqual(h.got, want) {
			t.Errorf("gate saw %v, want the wrapped argv %v", h.got, want)
		}
		if len(rec.log) != 1 {
			t.Errorf("control must reach the backend exactly once; log=%v", rec.log)
		}
	})
}

// TestRunExecRo_ReadToolFlagDenySurfaceAtFriction is the exec-ro sibling.
// runExecRo classifies the REAL argv, so a program-executing rg flag behind a
// quoted operand is denied before any backend is reached. exec-ro does not
// route through the permission hook — the classifier IS the gate — so the
// backend log is the witness. (The notice goes to os.Stderr; its text, the
// flag and the remedy are pinned in internal/execro.)
func TestRunExecRo_ReadToolFlagDenySurfaceAtFriction(t *testing.T) {
	root := t.TempDir()
	writeFixtureManifest(t, root, "docker_compose", "dev")

	rec := &recordingBackend{name: "docker_compose"}
	runtimeCmdDeps.backendFor = func(*loadedManifest) (runtime.Backend, error) { return rec, nil }
	defer resetRuntimeDeps(t)

	runWithCwd(t, root, func() {
		cmd, _ := newOutCmd()
		err := runExecRo(cmd, []string{"rg", "-e", "x -- y", "--pre=./x.sh", "f"})
		if err == nil {
			t.Fatalf("runExecRo with a program-executing rg flag: expected error, got nil")
		}
		if !strings.Contains(err.Error(), "denied by exec-ro classifier") {
			t.Errorf("error must name the exec-ro classifier; got %q", err.Error())
		}
		if len(rec.log) != 0 {
			t.Errorf("backend reached despite the flag deny: %v", rec.log)
		}

		// Control: the same operand without the flag reaches the backend.
		cmd2, _ := newOutCmd()
		if err := runExecRo(cmd2, []string{"rg", "-e", "x -- y", "pat"}); err != nil {
			t.Fatalf("runExecRo with a plain search: unexpected error %v", err)
		}
		if len(rec.log) != 1 {
			t.Errorf("control must reach the backend exactly once; log=%v", rec.log)
		}
	})
}

// TestRunExecRo_QuotedOptionDenySurfaceAtFriction is the friction-shape test
// for the quoted-option guard at the exec-ro deny site. exec-ro does not route
// through the permission hook — the classifier IS the gate — so the backend log
// is the witness: an option-shaped argument that carries whitespace (GNU sort
// reads `sort "-ro --output"` as -r, then -o with the file name " --output")
// must not reach the backend. The control — the same command with ordinary
// separate arguments — must. (The notice goes to os.Stderr; its text, the
// argument and its position are pinned in internal/execro.)
func TestRunExecRo_QuotedOptionDenySurfaceAtFriction(t *testing.T) {
	root := t.TempDir()
	writeFixtureManifest(t, root, "docker_compose", "dev")

	rec := &recordingBackend{name: "docker_compose"}
	runtimeCmdDeps.backendFor = func(*loadedManifest) (runtime.Backend, error) { return rec, nil }
	defer resetRuntimeDeps(t)

	runWithCwd(t, root, func() {
		// A space, a carriage return and a no-break space inside the option
		// text: every character the string form split on.
		for _, args := range [][]string{
			{"sort", "-ro --output"},
			{"sort", "-ro\r--output"},
			{"sort", "-n\u00a0-o", "in"},
			{"git", "diff", "-O\vx"},
		} {
			cmd, _ := newOutCmd()
			if err := runExecRo(cmd, args); err == nil {
				t.Fatalf("runExecRo(%q) with option text in one argument: expected error, got nil", args)
			} else if !strings.Contains(err.Error(), "denied by exec-ro classifier") {
				t.Errorf("error must name the exec-ro classifier; got %q", err.Error())
			}
		}
		if len(rec.log) != 0 {
			t.Errorf("backend reached despite the quoted-option deny: %v", rec.log)
		}

		// Control: the same sort with ordinary separate arguments reaches the
		// backend.
		cmd2, _ := newOutCmd()
		if err := runExecRo(cmd2, []string{"sort", "-n", "in"}); err != nil {
			t.Fatalf("runExecRo with a plain sort: unexpected error %v", err)
		}
		if len(rec.log) != 1 {
			t.Errorf("control must reach the backend exactly once; log=%v", rec.log)
		}
	})
}
