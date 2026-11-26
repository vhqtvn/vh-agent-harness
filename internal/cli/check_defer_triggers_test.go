package cli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// stageDeferTriggersTemplate copies the TEMPLATE script (source of truth,
// independent of whether `make update` has been run) into a hermetic scratch
// tree and returns the node binary, the scratch root and the script copy.
func stageDeferTriggersTemplate(t *testing.T) (nodeBin, scratch, dst string) {
	t.Helper()
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skipf("node not on PATH; skipping rendered-script test: %v", err)
	}

	root := findModuleRoot(t)
	src := filepath.Join(root, "templates", "core", ".opencode", "scripts", "check-defer-triggers.mjs")
	body, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read template script %s: %v", src, err)
	}

	// Place the copy at <scratch>/.opencode/scripts/ so the script's
	// __dirname-based repoRoot() (path.resolve(__dirname, "..", ".."))
	// resolves to <scratch>, keeping the run hermetic and cwd-robust.
	scratch = t.TempDir()
	dst = filepath.Join(scratch, ".opencode", "scripts", "check-defer-triggers.mjs")
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatalf("mkdir scratch scripts dir: %v", err)
	}
	if err := os.WriteFile(dst, body, 0o644); err != nil {
		t.Fatalf("write scratch script: %v", err)
	}
	return nodeBin, scratch, dst
}

// runDeferTriggersScript runs the staged script exactly as a user would
// (`node <script> <args>` from the scratch root) and returns the exit status
// with stdout and stderr, so callers assert on what the command does.
func runDeferTriggersScript(t *testing.T, nodeBin, dst, scratch string, args ...string) (exitCode int, stdout, stderr string) {
	t.Helper()
	cmd := exec.Command(nodeBin, append([]string{dst}, args...)...)
	cmd.Dir = scratch
	var outb, errb strings.Builder
	cmd.Stdout = &outb
	cmd.Stderr = &errb
	// Bound the run so a hung process fails the test instead of hanging CI.
	timer := time.AfterFunc(30*time.Second, func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	})
	defer timer.Stop()

	runErr := cmd.Run()
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			return exitErr.ExitCode(), outb.String(), errb.String()
		}
		t.Fatalf("node spawn error: %v\nstderr: %s", runErr, errb.String())
	}
	return 0, outb.String(), errb.String()
}

// TestCheckDeferTriggersScriptLoads is a regression guard for a
// dead-on-arrival import bug. templates/core/.opencode/scripts/check-defer-triggers.mjs
// once imported repoRoot() from "../../plugins/shell-guard-core.js" — one "../"
// too many — so node resolved it to <repo-root>/plugins/shell-guard-core.js
// (which does not exist) and threw ERR_MODULE_NOT_FOUND before main() ran. The
// entire R6 promotion-aid referenced canonically in AGENTS.md as
// `node .opencode/scripts/check-defer-triggers.mjs` was therefore dead, and the
// bug shipped to every consumer via the templates/core embed.
//
// This smoke test runs the staged TEMPLATE copy (see
// stageDeferTriggersTemplate) against a missing tasks dir. It asserts the
// module loads, main() reaches the degrade path, exits 0, and no
// module-resolution error escapes — so any future broken import fails the
// suite immediately.
func TestCheckDeferTriggersScriptLoads(t *testing.T) {
	nodeBin, scratch, dst := stageDeferTriggersTemplate(t)

	// --tasks points at a path that does not exist, exercising the degrade
	// branch (the script's contract is: never blocking, exit 0 on any valid
	// invocation; a missing tasks dir is a non-fatal degrade).
	missingTasks := filepath.Join(scratch, "nonexistent-tasks-for-test")
	exitCode, stdout, stderr := runDeferTriggersScript(t, nodeBin, dst, scratch, "--tasks", missingTasks)

	combined := stdout + stderr

	// Regression guard: a broken ESM import throws ERR_MODULE_NOT_FOUND and
	// never reaches main(). Catch both the node error code/message so a
	// re-introduced dangling import fails loudly here.
	if strings.Contains(combined, "ERR_MODULE_NOT_FOUND") ||
		strings.Contains(combined, "Cannot find module") {
		t.Fatalf("script failed to load — broken import regressed:\n%s", combined)
	}

	if exitCode != 0 {
		t.Fatalf("expected exit 0 (script is promoter-use-only and never blocks; "+
			"a missing tasks dir is a non-fatal degrade), got %d\n%s", exitCode, combined)
	}

	// The degrade path must announce the missing dir and that it is non-blocking.
	if !strings.Contains(stdout, "no tasks dir") {
		t.Fatalf("expected degrade message mentioning 'no tasks dir', got stdout:\n%s", stdout)
	}
	if !strings.Contains(stdout, "never blocking") {
		t.Fatalf("expected degrade message to state 'never blocking', got stdout:\n%s", stdout)
	}
}

// usageExit is the script's USAGE_EXIT (sysexits EX_USAGE): outside the
// result-code space (0 advisory/clear, 1 blocker or missing dispositions,
// 2 evaluator-error) so a refused invocation can never be read as a result.
const usageExit = 64

// TestCheckDeferTriggersValidInvocations pins that the invocation contract
// did not narrow any VALID form: both `--name value` and `--name=value`, in
// any order, with or without an explicit --mode, still reach the promoter
// report and exit 0. (A missing tasks dir is the non-fatal degrade path.)
func TestCheckDeferTriggersValidInvocations(t *testing.T) {
	nodeBin, scratch, dst := stageDeferTriggersTemplate(t)
	missingTasks := filepath.Join(scratch, "nonexistent-tasks-for-test")

	for _, args := range [][]string{
		{"--tasks", missingTasks},
		{"--tasks=" + missingTasks},
		{"--mode=promoter", "--tasks", missingTasks},
		{"--tasks=" + missingTasks, "--mode", "promoter"},
		{"--mode=promoter"},
		{},
	} {
		exitCode, stdout, stderr := runDeferTriggersScript(t, nodeBin, dst, scratch, args...)
		if exitCode != 0 {
			t.Fatalf("%v: a valid invocation must exit 0, got %d\nstdout:\n%s\nstderr:\n%s", args, exitCode, stdout, stderr)
		}
		if stderr != "" {
			t.Fatalf("%v: a valid invocation must print nothing on stderr, got:\n%s", args, stderr)
		}
		if !strings.Contains(stdout, "never blocking") {
			t.Fatalf("%v: expected the promoter report (or its degrade note), got stdout:\n%s", args, stdout)
		}
	}
}

// TestCheckDeferTriggersUsageErrors pins the invocation contract at the
// command layer: an invalid invocation is refused BEFORE anything is
// evaluated — nothing on stdout, the usage line plus a `usage error:` line
// naming the problem on stderr, exit 64 (never 0, 1 or 2).
func TestCheckDeferTriggersUsageErrors(t *testing.T) {
	nodeBin, scratch, dst := stageDeferTriggersTemplate(t)
	fullSHA := strings.Repeat("a", 40)

	cases := []struct {
		name string
		args []string
		want string // fragment the `usage error:` line must carry
	}{
		{"unknown mode (equals form)", []string{"--mode=bogus"}, "unknown --mode 'bogus'"},
		{"unknown mode (space form)", []string{"--mode", "bogus"}, "unknown --mode 'bogus'"},
		{"mode values are exact", []string{"--mode=Release"}, "unknown --mode 'Release'"},
		{"unknown option", []string{"--bogus"}, "unknown option '--bogus'"},
		{"unknown option (equals form)", []string{"--bogus=1"}, "unknown option '--bogus'"},
		{"positional argument", []string{"extra"}, "unexpected argument 'extra'"},
		// The option table is a plain object: a bare token named after an
		// inherited member must stay a positional argument, never an option.
		{"positional argument named after an Object.prototype member", []string{"toString", "x"}, "unexpected argument 'toString'"},
		{"positional __proto__", []string{"__proto__", "x"}, "unexpected argument '__proto__'"},
		{"missing value", []string{"--since"}, "--since requires a value"},
		{"missing value (equals form)", []string{"--since="}, "--since requires a non-empty value"},
		{"flag followed by a flag", []string{"--since", "--bogus", "release"}, "--since requires a value"},
		{"repeated option", []string{"--tasks", "a", "--tasks", "b"}, "--tasks may be given at most once"},
		{"repeated option, same value", []string{"--since=v0.1.0", "--since=v0.1.0"}, "--since may be given at most once"},
		{"release-only option in the default mode", []string{"--release-version", "v9.9.9"}, "--release-version is release-only"},
		{"release-only option in promoter mode", []string{"--mode=promoter", "--release-version", "v9.9.9"}, "--release-version is release-only"},
		{"release-only --commit in the default mode", []string{"--commit", fullSHA}, "--commit is release-only"},
		{"release-only option in release-prep mode", []string{"--mode=release-prep", "--override-confirmed-version", "v9.9.9"}, "--override-confirmed-version is release-only"},
		{"--help does not excuse an invalid argument", []string{"--help", "--bogus"}, "unknown option '--bogus'"},
	}
	for _, tc := range cases {
		exitCode, stdout, stderr := runDeferTriggersScript(t, nodeBin, dst, scratch, tc.args...)
		if exitCode != usageExit {
			t.Fatalf("%s %v: expected exit %d (usage error), got %d\nstdout:\n%s\nstderr:\n%s",
				tc.name, tc.args, usageExit, exitCode, stdout, stderr)
		}
		if stdout != "" {
			t.Fatalf("%s %v: a usage error must put nothing on stdout, got:\n%s", tc.name, tc.args, stdout)
		}
		if !strings.HasPrefix(stderr, "usage: check-defer-triggers.mjs ") {
			t.Fatalf("%s %v: stderr must start with the usage line, got:\n%s", tc.name, tc.args, stderr)
		}
		if !strings.Contains(stderr, "check-defer-triggers: usage error: "+tc.want) {
			t.Fatalf("%s %v: stderr must name the problem (%q), got:\n%s", tc.name, tc.args, tc.want, stderr)
		}
		if !strings.Contains(stderr, "nothing was evaluated") {
			t.Fatalf("%s %v: stderr must state that nothing was evaluated, got:\n%s", tc.name, tc.args, stderr)
		}
	}
}

// TestCheckDeferTriggersHelpExitsZero pins --help: usage text on stdout,
// nothing on stderr, exit 0 — alone and alongside valid arguments.
func TestCheckDeferTriggersHelpExitsZero(t *testing.T) {
	nodeBin, scratch, dst := stageDeferTriggersTemplate(t)

	aloneExit, aloneOut, aloneErr := runDeferTriggersScript(t, nodeBin, dst, scratch, "--help")
	if aloneExit != 0 {
		t.Fatalf("--help must exit 0, got %d\nstderr:\n%s", aloneExit, aloneErr)
	}
	if aloneErr != "" {
		t.Fatalf("--help must print nothing on stderr, got:\n%s", aloneErr)
	}
	if !strings.HasPrefix(aloneOut, "usage: check-defer-triggers.mjs ") {
		t.Fatalf("--help must start with the usage line, got:\n%s", aloneOut)
	}
	for _, phrase := range []string{"at most once", "release-only", "Exit codes:", "64 = usage error"} {
		if !strings.Contains(aloneOut, phrase) {
			t.Fatalf("--help must document the invocation contract (missing %q), got:\n%s", phrase, aloneOut)
		}
	}

	withArgsExit, withArgsOut, withArgsErr := runDeferTriggersScript(t, nodeBin, dst, scratch, "--tasks", filepath.Join(scratch, "tasks"), "-h")
	if withArgsExit != 0 || withArgsErr != "" {
		t.Fatalf("--help alongside valid arguments must exit 0 with nothing on stderr, got %d\n%s", withArgsExit, withArgsErr)
	}
	if withArgsOut != aloneOut {
		t.Fatalf("--help must print the same text whatever valid arguments accompany it")
	}
}

// findModuleRoot walks up from cwd until it finds go.mod. go test runs with
// cwd = the package source dir (.../internal/cli), so the module root (where
// templates/ lives) is a few parents up. Mirrors the helper in
// internal/permission/shellguard_hook_test.go; duplicated here to keep the
// smoke test self-contained within the cli package.
func findModuleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for i := 0; i < 20; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Fatalf("go.mod not found walking up from %s", dir)
	return ""
}
