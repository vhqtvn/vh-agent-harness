package resolver

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/vhqtvn/vh-agent-harness/internal/redlines"
)

// The roster's user-level file must sit beside the redlines registry, under
// the SAME XDG convention. Nothing here writes to either location: the tests
// only resolve paths against overridden env vars.
func TestUserRosterPath_ParityWithRedlinesRegistry(t *testing.T) {
	cases := map[string]struct{ xdg, home string }{
		"home":  {home: "/home/nobody"},
		"xdg":   {xdg: "/xdg/config", home: "/home/nobody"},
		"rel":   {xdg: "relative/config", home: "/home/nobody"},
		"empty": {xdg: "", home: "/home/nobody"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", c.xdg)
			t.Setenv("HOME", c.home)
			got, err := UserRosterPath()
			if err != nil {
				t.Fatalf("UserRosterPath: %v", err)
			}
			reg, err := redlines.UserRegistryPath()
			if err != nil {
				t.Fatalf("redlines.UserRegistryPath: %v", err)
			}
			// <base>/vh-agent-harness/redlines/registry.yml  ->  <base>/vh-agent-harness
			harnessDir := filepath.Dir(filepath.Dir(reg))
			want := filepath.Join(harnessDir, UserRosterFileName)
			if got != want {
				t.Fatalf("UserRosterPath = %q, want %q (beside the redlines registry)", got, want)
			}
			// The display form never carries an absolute home path.
			display := UserRosterDisplayPath(got)
			if c.xdg != "" && filepath.IsAbs(c.xdg) {
				if display != "$XDG_CONFIG_HOME/"+UserHarnessConfigDir+"/"+UserRosterFileName {
					t.Fatalf("display path under XDG = %q", display)
				}
			} else if display != "~/.config/"+UserHarnessConfigDir+"/"+UserRosterFileName {
				t.Fatalf("display path under HOME = %q", display)
			}
		})
	}
}

func TestUserRosterDisplayPath_NeverExposesHome(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "/home/secret-operator")
	p, err := UserRosterPath()
	if err != nil {
		t.Fatalf("UserRosterPath: %v", err)
	}
	display := UserRosterDisplayPath(p)
	if display != "~/.config/vh-agent-harness/review-roster.json" {
		t.Fatalf("display = %q", display)
	}
	if strings.Contains(display, "secret-operator") {
		t.Fatalf("the display path leaked the home directory: %q", display)
	}
}

// TestUserConfigFilePath_FleetAllowlist pins the fleet allowlist location
// beside the user-level roster file under the SAME XDG convention (Handoff
// H3). Only paths are resolved; nothing is written to either location.
func TestUserConfigFilePath_FleetAllowlist(t *testing.T) {
	cases := map[string]struct{ xdg, home string }{
		"home":  {home: "/home/nobody"},
		"xdg":   {xdg: "/xdg/config", home: "/home/nobody"},
		"rel":   {xdg: "relative/config", home: "/home/nobody"},
		"empty": {xdg: "", home: "/home/nobody"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", c.xdg)
			t.Setenv("HOME", c.home)
			roster, err := UserRosterPath()
			if err != nil {
				t.Fatalf("UserRosterPath: %v", err)
			}
			fleet, err := UserConfigFilePath(UserFleetFileName)
			if err != nil {
				t.Fatalf("UserConfigFilePath(%q): %v", UserFleetFileName, err)
			}
			if got, want := filepath.Base(fleet), UserFleetFileName; got != want {
				t.Fatalf("base name = %q, want %q", got, want)
			}
			if filepath.Dir(fleet) != filepath.Dir(roster) {
				t.Fatalf("fleet allowlist %q must sit beside the roster file %q", fleet, roster)
			}
			if !filepath.IsAbs(fleet) {
				t.Fatalf("fleet allowlist path must be absolute: %q", fleet)
			}
			// The roster helpers stay thin delegates of the generic pair.
			if generic, err := UserConfigFilePath(UserRosterFileName); err != nil || generic != roster {
				t.Fatalf("UserRosterPath %q diverged from UserConfigFilePath: %q %v", roster, generic, err)
			}
			if UserRosterDisplayPath(roster) != UserConfigDisplayPath(roster) {
				t.Fatalf("the roster display helper must delegate to UserConfigDisplayPath")
			}
			// The display form never carries an absolute home path.
			display := UserConfigDisplayPath(fleet)
			if c.xdg != "" && filepath.IsAbs(c.xdg) {
				if display != "$XDG_CONFIG_HOME/"+UserHarnessConfigDir+"/"+UserFleetFileName {
					t.Fatalf("display path under XDG = %q", display)
				}
			} else if display != "~/.config/"+UserHarnessConfigDir+"/"+UserFleetFileName {
				t.Fatalf("display path under HOME = %q", display)
			}
		})
	}
}

func TestUserConfigDisplayPath_NeverExposesHome(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "/home/secret-operator")
	p, err := UserConfigFilePath(UserFleetFileName)
	if err != nil {
		t.Fatalf("UserConfigFilePath: %v", err)
	}
	for _, in := range []string{p, filepath.Join(filepath.Dir(p), "nested", "x.json")} {
		display := UserConfigDisplayPath(in)
		if strings.Contains(display, "secret-operator") || strings.Contains(display, "/home/") {
			t.Fatalf("the display path leaked the home directory: %q", display)
		}
	}
	if display := UserConfigDisplayPath(p); display != "~/.config/vh-agent-harness/fleet.json" {
		t.Fatalf("display = %q", display)
	}
	// A path outside the config base is returned unchanged (slash-normalized).
	if display := UserConfigDisplayPath("/elsewhere/x.json"); display != "/elsewhere/x.json" {
		t.Fatalf("outside-base display = %q", display)
	}
	// An unresolvable base degrades to the bare file name, never to a guess.
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "relative/config")
	if display := UserConfigDisplayPath("/home/secret-operator/.config/vh-agent-harness/fleet.json"); display != UserFleetFileName {
		t.Fatalf("unresolvable-base display = %q", display)
	}
	if _, err := UserConfigFilePath(UserFleetFileName); err == nil {
		t.Fatalf("an unresolvable base must be an error")
	}
}

func TestLegacySelectorNonEmpty(t *testing.T) {
	root := t.TempDir()
	const id = "commit-reviewer-a"
	if nonEmpty, err := LegacySelectorNonEmpty(root, id); nonEmpty || err != nil {
		t.Fatalf("a missing selector is unset, not an error: %v %v", nonEmpty, err)
	}
	if err := os.MkdirAll(filepath.Join(root, LegacySelectorDir), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(LegacySelectorPath(root, id), []byte("  \n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if nonEmpty, err := LegacySelectorNonEmpty(root, id); nonEmpty || err != nil {
		t.Fatalf("a blank selector is unset, not an error: %v %v", nonEmpty, err)
	}
	if err := os.WriteFile(LegacySelectorPath(root, id), []byte(" provider/model \n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if nonEmpty, err := LegacySelectorNonEmpty(root, id); !nonEmpty || err != nil {
		t.Fatalf("a non-blank selector is set: %v %v", nonEmpty, err)
	}
	if want := filepath.Join(LegacySelectorDir, id); filepath.ToSlash(strings.TrimPrefix(LegacySelectorPath(root, id), root+string(filepath.Separator))) != want {
		t.Fatalf("selector path shape: %q", LegacySelectorPath(root, id))
	}
}

// TestLegacySelectorNonEmpty_UnreadableIsHardError is the B3 regression. A
// selector that exists but cannot be READ used to report "unset" for every
// os.ReadFile error, so a directory or a permission-denied file at the
// selector path silently rebound the seat. It is now a hard error naming the
// repo-relative selector path. The directory case is deterministic on Linux
// (read(2) on a directory fails with EISDIR); the permission case cannot be
// exercised as root, which bypasses the mode bits.
func TestLegacySelectorNonEmpty_UnreadableIsHardError(t *testing.T) {
	const id, rel = "commit-reviewer-a", LegacySelectorDir + "/commit-reviewer-a"

	t.Run("directory", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(LegacySelectorPath(root, id), 0o755); err != nil {
			t.Fatalf("plant a directory at the selector path: %v", err)
		}
		nonEmpty, err := LegacySelectorNonEmpty(root, id)
		if err == nil || nonEmpty {
			t.Fatalf("a directory at the selector path must be a hard error, never unset=%v err=%v", nonEmpty, err)
		}
		for _, want := range []string{"review roster", "legacy model selector", rel} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error %q must name %q", err.Error(), want)
			}
		}
	})

	t.Run("permission denied", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads a 0000 file: the permission-denied path is not reachable as root")
		}
		root := t.TempDir()
		p := LegacySelectorPath(root, id)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir selectors: %v", err)
		}
		if err := os.WriteFile(p, []byte("provider/model\n"), 0o644); err != nil {
			t.Fatalf("write selector: %v", err)
		}
		if err := os.Chmod(p, 0o000); err != nil {
			t.Fatalf("chmod selector: %v", err)
		}
		nonEmpty, err := LegacySelectorNonEmpty(root, id)
		if err == nil || nonEmpty {
			t.Fatalf("a permission-denied selector must be a hard error, never unset=%v err=%v", nonEmpty, err)
		}
		if !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("the cause must stay inspectable through the wrap: %v", err)
		}
		if !strings.Contains(err.Error(), rel) {
			t.Fatalf("error %q must name the selector path %q", err.Error(), rel)
		}
	})
}

func TestLegacySelectorIDs(t *testing.T) {
	user := mustDecl(t, SourceUser, testUserSource, `{"reviewers":{"commit-reviewer-sec-audit":{},"commit-reviewer-b":{"order":5}}}`)
	repo := mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-perf-lens":{}}}`)
	want := []string{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d", "commit-reviewer-e", "commit-reviewer-perf-lens", "commit-reviewer-sec-audit"}
	if got := LegacySelectorIDs(loadShippedBase(t), nil, user, repo); !reflect.DeepEqual(got, want) {
		t.Fatalf("LegacySelectorIDs = %v, want %v", got, want)
	}
	// A base seat that sits in a tier but not in panel.leaf_roles (the
	// graceful generalist default) is still read.
	bare := &BaseRoster{Tiers: []BaseTier{{Name: "free", Leaves: []string{"commit-reviewer-a"}}}}
	if got := LegacySelectorIDs(bare); !reflect.DeepEqual(got, []string{"commit-reviewer-a"}) {
		t.Fatalf("a tier leaf without a leaf_roles entry must still be read: %v", got)
	}
	if got := LegacySelectorIDs(nil, nil); len(got) != 0 {
		t.Fatalf("no base, no layers: %v", got)
	}
}
