package resolver

// Reviewer-roster compiler, part 3: user-level and repo-local input
// locations of the reviewer-roster compiler (Handoff H1a). Path resolution
// plus the ONE read this package performs — the legacy model selector, whose
// unreadable state must stay a hard error. Everything else is read by the
// CLI seam; tests exercise it through fixtures.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// userConfigBase resolves the user configuration base with the SAME XDG
// convention the harness already uses for the redlines registry
// (internal/redlines/registry.go) and the auto-tool-gate plugin config:
//
//	$XDG_CONFIG_HOME    (when set, non-empty and absolute)
//	else $HOME/.config
//
// A RELATIVE XDG_CONFIG_HOME is ignored (XDG spec §1.4). The convention is
// implemented explicitly rather than via os.UserConfigDir (which varies by
// GOOS) so the path is identical to the established harness convention.
func userConfigBase() (string, error) {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" && filepath.IsAbs(xdg) {
		return xdg, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("review roster: resolve user config base: %w", err)
	}
	if home == "" {
		return "", fmt.Errorf("review roster: resolve user config base: HOME is empty and XDG_CONFIG_HOME is unset or relative")
	}
	return filepath.Join(home, ".config"), nil
}

// UserRosterPath resolves the user-level declarations file:
//
//	$XDG_CONFIG_HOME/vh-agent-harness/review-roster.json   (XDG set, absolute)
//	else $HOME/.config/vh-agent-harness/review-roster.json
//
// Existence is not required and nothing is created.
func UserRosterPath() (string, error) {
	base, err := userConfigBase()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, UserHarnessConfigDir, UserRosterFileName), nil
}

// UserRosterDisplayPath returns a display form of the user-level path that
// never exposes the operator's home directory (the artifacts and previews
// record it, and the artifact is a committed file). The config base is
// replaced by $XDG_CONFIG_HOME when it was set, else by ~/.config.
func UserRosterDisplayPath(abs string) string {
	base, err := userConfigBase()
	if err != nil {
		return UserRosterFileName
	}
	if rel, rerr := filepath.Rel(base, abs); rerr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		origin := "~/.config"
		if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" && filepath.IsAbs(xdg) {
			origin = "$XDG_CONFIG_HOME"
		}
		return filepath.ToSlash(filepath.Join(origin, rel))
	}
	return filepath.ToSlash(abs)
}

// RepoRosterPath returns the repo-level declarations file under repoRoot.
// Existence is not required and nothing is created.
func RepoRosterPath(repoRoot string) string {
	return filepath.Join(repoRoot, filepath.FromSlash(RepoRosterDeclRelPath))
}

// LegacySelectorPath returns the repo-local legacy model selector path of one
// reviewer agent (.local/config/agent-model/<agent-id>). The file is
// operator-managed and gitignored; the compiler only ever READS it.
func LegacySelectorPath(repoRoot, agentID string) string {
	return filepath.Join(repoRoot, filepath.FromSlash(LegacySelectorDir), agentID)
}

// LegacySelectorNonEmpty reports whether the legacy selector for agentID
// exists and holds a non-blank model string.
//
// Only a MISSING file and BLANK content count as unset — (false, nil), the
// state that lets the seat resolve to the intentionally-unresolved binding.
// Any other read failure (a directory at the selector path, a permission
// error, an I/O error) is a HARD error naming the selector path: an unreadable
// selector must never degrade into "unset" and silently rebind the seat to a
// declaration or to the session-model fallback (Decision 7.4 keeps unreadable
// files distinct from intentionally-unresolved inputs).
func LegacySelectorNonEmpty(repoRoot, agentID string) (bool, error) {
	rel := LegacySelectorDir + "/" + agentID
	data, err := os.ReadFile(LegacySelectorPath(repoRoot, agentID))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("review roster: read the legacy model selector %s: %w", rel, err)
	}
	return len(strings.TrimSpace(string(data))) > 0, nil
}

// LegacySelectorIDs returns, sorted, every reviewer ID whose legacy model
// selector a compile must read: each seat of the base (the tier leaves and
// the panel.leaf_roles keys) plus every reviewer a supplied layer declares.
// It is PURE (paths only) so the seam reads exactly one selector per seat,
// in a deterministic order, and never misses a seat the compiler can bind.
// A nil layer is skipped.
func LegacySelectorIDs(base *BaseRoster, layers ...*LayerDeclarations) []string {
	seen := map[string]bool{}
	if base != nil {
		for _, t := range base.Tiers {
			for _, leaf := range t.Leaves {
				seen[leaf] = true
			}
		}
		if base.Panel != nil {
			for id := range base.Panel.LeafRoles {
				seen[id] = true
			}
		}
	}
	for _, layer := range layers {
		if layer == nil {
			continue
		}
		for id := range layer.Reviewers {
			seen[id] = true
		}
	}
	return sortedKeys(seen)
}
