package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vhqtvn/vh-agent-harness/internal/substrate"
)

// runUpdateRestartHintDryRun runs a non-interactive `update --dry-run`
// against target (the flag is the package variable the CLI flag binds to) and
// returns stdout.
func runUpdateRestartHintDryRun(t *testing.T, target string) (string, error) {
	t.Helper()
	savedTarget, savedTTY, savedDry := updateTargetFlag, updateStdinIsTTY, updateDryRun
	t.Cleanup(func() { updateTargetFlag, updateStdinIsTTY, updateDryRun = savedTarget, savedTTY, savedDry })
	updateTargetFlag = target
	updateStdinIsTTY = func() bool { return false }
	updateDryRun = true
	cmd, buf := newOutCmd()
	err := runUpdate(cmd, []string{})
	return buf.String(), err
}

// TestUpdateRestartHintWiring drives the REAL update path on scratch
// installs; the pure-helper tests above would stay green if the call-site in
// executeRepoUpdate were removed. A minimal install is byte-identical to what
// `update` renders for its profile, so an unchanged rerun writes nothing and
// prints no hint. Selecting the core/worker-read-only capability in the
// profile then makes a live update CREATE `.opencode/agents/worker-read-only.md`
// (WriteSucceeded) and it must print the hint naming agent prompts exactly
// once; `--dry-run` on the same state writes nothing and prints no hint. The
// dry-run and the live run use separate roots because two `update` calls in
// one test process can observe each other's in-memory state — a condition a
// real CLI invocation (one update per process) never has.
func TestUpdateRestartHintWiring(t *testing.T) {
	const marker = "restart opencode so the running session picks up newly added/changed"
	profile := "profile: minimal\nfeatures:\n  backlog: true\noverlays: []\npolicy_packs: []\ncapabilities:\n  - core/worker-read-only\n"
	agentRel := filepath.Join(".opencode", "agents", "worker-read-only.md")

	t.Run("dry-run is quiet and writes nothing", func(t *testing.T) {
		root := t.TempDir()
		seamInstallMinimalInto(t, root)
		writeProfile(t, root, profile)
		out, err := runUpdateRestartHintDryRun(t, root)
		if err != nil {
			t.Fatalf("dry-run: %v", err)
		}
		if strings.Contains(out, marker) {
			t.Errorf("--dry-run writes nothing and must print no restart hint")
		}
		if _, err := os.Stat(filepath.Join(root, agentRel)); err == nil {
			t.Errorf("--dry-run must not render the capability-gated agent prompt")
		}
	})

	t.Run("live update that writes an agent prompt prints it once", func(t *testing.T) {
		root := t.TempDir()
		seamInstallMinimalInto(t, root)

		out, _, err := runUpdateTargetStderr(t, root)
		if err != nil {
			t.Fatalf("unchanged rerun: %v", err)
		}
		if !strings.Contains(out, "seam reconciled") {
			t.Fatalf("unchanged rerun must complete the reconcile")
		}
		if strings.Contains(out, marker) {
			t.Errorf("a write-free rerun must print no restart hint")
		}

		writeProfile(t, root, profile)
		out, _, err = runUpdateTargetStderr(t, root)
		if err != nil {
			t.Fatalf("live rerun: %v", err)
		}
		if _, err := os.Stat(filepath.Join(root, agentRel)); err != nil {
			t.Fatalf("live rerun must render the capability-gated agent prompt: %v", err)
		}
		want := marker + " agent prompts"
		if !strings.Contains(out, want) {
			t.Errorf("a live update that wrote an agent prompt must print %q", want)
		}
		if n := strings.Count(out, marker); n != 1 {
			t.Errorf("exactly one restart hint line expected, got %d", n)
		}

		// The hint is write-triggered: a further unchanged rerun is quiet again.
		out, _, err = runUpdateTargetStderr(t, root)
		if err != nil {
			t.Fatalf("second unchanged rerun: %v", err)
		}
		if strings.Contains(out, marker) {
			t.Errorf("a byte-identical rerun after the write must print no restart hint")
		}
	})
}

// The update path's restart hint used to fire for skill files only. opencode
// also keeps agent prompts for the process lifetime: after an update rewrote
// agent charters, fresh subagents of the still-running session were given the
// OLD charters while quoting the rewritten AGENTS.md. These tests pin the
// extended trigger: every per-process-cached input tree that was actually
// written is named, in a fixed order, and a write-free reconcile stays quiet.

func TestUpdateTouchedProcessCachedInputs(t *testing.T) {
	w := func(p string) substrate.FileOutcome {
		return substrate.FileOutcome{Path: p, WriteState: substrate.WriteSucceeded}
	}
	noop := func(p string) substrate.FileOutcome {
		// A byte-identical managed file is not written: its live-write state
		// stays not_attempted.
		return substrate.FileOutcome{Path: p, WriteState: substrate.WriteNotAttempted}
	}
	cases := []struct {
		name string
		in   []substrate.FileOutcome
		want []string
	}{
		{"agent prompt written → named", []substrate.FileOutcome{w(".opencode/agents/build.md")}, []string{"agent prompts"}},
		{"command written → named", []substrate.FileOutcome{w(".opencode/commands/checkpoint-save.md")}, []string{"commands"}},
		{"plugin written → named", []substrate.FileOutcome{w(".opencode/plugins/coordination-hints.js")}, []string{"plugins"}},
		{"skill written → named (D1 unchanged)", []substrate.FileOutcome{w(".opencode/skills/backlog/SKILL.md")}, []string{"skills"}},
		{"all four, unordered input → fixed print order", []substrate.FileOutcome{
			w(".opencode/skills/backlog/SKILL.md"),
			w(".opencode/plugins/x.js"),
			w(".opencode/commands/y.md"),
			w(".opencode/agents/z.md"),
		}, []string{"agent prompts", "commands", "plugins", "skills"}},
		{"docs and AGENTS.md only → no hint (delivered fresh)", []substrate.FileOutcome{
			w("AGENTS.md"), w("docs/coordination/HANDOFF_TEMPLATE.md"), w(".opencode/docs/x.md"),
		}, nil},
		{"byte-identical reconcile (no write) → quiet", []substrate.FileOutcome{
			noop(".opencode/agents/build.md"), noop(".opencode/skills/backlog/SKILL.md"),
		}, nil},
		{"look-alike prefix is not an agent path", []substrate.FileOutcome{w(".opencode/agents-extra/z.md")}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := updateTouchedProcessCachedInputs(tc.in)
			if strings.Join(got, "|") != strings.Join(tc.want, "|") {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestUpdateRestartHint(t *testing.T) {
	if got := updateRestartHint(nil); got != "" {
		t.Fatalf("no surfaces → no hint; got %q", got)
	}
	got := updateRestartHint([]string{"agent prompts", "skills"})
	for _, want := range []string{
		"restart opencode so the running session picks up newly added/changed agent prompts, skills",
		"observed for agent prompts",
		"assumed for commands",
		"AGENTS.md itself is delivered fresh",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("hint must contain %q; got:\n%s", want, got)
		}
	}
	if n := strings.Count(strings.Trim(got, "\n"), "\n"); n != 0 {
		t.Errorf("hint must stay one line; got %d internal newlines:\n%s", n, got)
	}
}

// The fleet's restart accounting keys on the skill-only predicate; it must
// keep answering for a written skill and must not widen silently.
func TestUpdateTouchedSkillsStaysSkillOnly(t *testing.T) {
	yes := []substrate.FileOutcome{{Path: ".opencode/skills/backlog/SKILL.md", WriteState: substrate.WriteSucceeded}}
	if !updateTouchedSkills(yes) {
		t.Fatal("a written skill is a fleet restart trigger")
	}
	no := []substrate.FileOutcome{{Path: ".opencode/agents/build.md", WriteState: substrate.WriteSucceeded}}
	if updateTouchedSkills(no) {
		t.Fatal("the fleet predicate is skill-only by design; extend fleet.go deliberately if that changes")
	}
}
