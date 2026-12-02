package cli

// Dynamic reviewer registration (Handoff H1b).
//
// A declared reviewer slot compiles into a GENUINE registered agent: this file
// injects its agent block into the staged opencode.jsonc and contributes its
// permission rules as a synthesized permission pack for the canonical emitter.
// The agent block references the ONE body-only copy of the shared managed leaf
// prompt; no prompt body is ever hand-maintained, only the description varies
// per seat.

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/vhqtvn/vh-agent-harness/internal/jsonc"
	"github.com/vhqtvn/vh-agent-harness/internal/permconfig"
	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
)

const (
	// sharedLeafPromptRef is the prompt reference of every declared seat: the
	// GENERATED body-only copy of the shared leaf prompt (see
	// stageLeafPrompt and resolver.LeafPromptBody). It must not be the leaf
	// prompt file itself: OpenCode substitutes a {file:} reference with the
	// RAW file, so a declared seat would receive the YAML frontmatter on top
	// of the body while a shipped seat — a markdown-loaded agent — receives
	// the body alone. The leaf prompt bodies are byte-identical across the
	// shipped seats (only the frontmatter description differs), which
	// TestSeamRoster_SharedLeafPromptBodiesAreIdentical pins against the
	// embedded corpus, so one derived file serves every declared seat.
	sharedLeafPromptRef = "{file:" + resolver.LeafPromptRelPath + "}"
	// sharedLeafAgentID is the shipped seat whose permission rule every
	// declared seat shares (read-only leaf, deny-by-default).
	sharedLeafAgentID = "commit-reviewer-a"
	// reviewerOrchestratorID is the agent that may delegate to every seat.
	reviewerOrchestratorID = "commit-reviewer"
	// rosterPackName names the synthesized permission pack.
	rosterPackName = "review-roster"
)

// applyRosterToConfig registers the compiled roster's seats in the rendered
// opencode.jsonc and returns the permission pack that carries their rules.
//
// For every seat it applies the resolved model binding (resolver.EmittedModelRef
// is the one definition). An unresolved seat depends on the session-model
// fallback: when core/review-session-model-fallback is selected its block
// carries NO `model` key, so the seat inherits the calling session's model
// (the review consumers disclose that by seat, Decision 7.2); when it is not
// selected the seat keeps today's {file:./.local/config/agent-model/<id>}
// reference and the review is refused until a model is configured. A shipped
// seat must already carry its template block (its absence is a hard
// inconsistency). A declared seat gets a new block; a block already present
// under that ID is a collision with another agent definition and fails
// closed. rc == nil (the compiler bypassed) is a no-op returning the input
// unchanged.
func applyRosterToConfig(data []byte, rc *rosterCompile) ([]byte, permconfig.Pack, error) {
	if rc == nil || rc.roster == nil {
		return data, permconfig.Pack{}, nil
	}
	root, err := jsonc.Parse(data)
	if err != nil {
		return nil, permconfig.Pack{}, fmt.Errorf("review roster: parse opencode.jsonc: %w", err)
	}
	agents, _ := root["agent"].(map[string]any)
	if agents == nil {
		return nil, permconfig.Pack{}, errors.New("review roster: the rendered opencode.jsonc carries no agent table")
	}
	pack := permconfig.Pack{Name: rosterPackName, Agents: map[string]permconfig.PackAgent{}}
	for _, seat := range rc.roster.Seats {
		block, exists := agents[seat.ID].(map[string]any)
		if seat.Declared {
			if agents[seat.ID] != nil {
				return nil, permconfig.Pack{}, fmt.Errorf("review roster: declared slot %q collides with an agent that is already defined in the rendered config — choose another slot name", seat.ID)
			}
			block = declaredReviewerBlock(seat.ID)
			agents[seat.ID] = block
			pack.Agents[seat.ID] = permconfig.PackAgent{
				Location:     permconfig.CoreLocationRules[sharedLeafAgentID],
				Task:         []permconfig.TaskEntry{{Target: "*", Decision: permconfig.Deny}},
				DelegateFrom: []string{reviewerOrchestratorID},
			}
		} else if !exists {
			return nil, permconfig.Pack{}, fmt.Errorf("review roster: shipped seat %q has no agent block in the rendered config", seat.ID)
		}
		applySeatModel(block, seat, rc.roster.SessionModelFallback)
	}
	out, err := json.MarshalIndent(root, "", "    ")
	if err != nil {
		return nil, permconfig.Pack{}, fmt.Errorf("review roster: marshal opencode.jsonc: %w", err)
	}
	return append(out, '\n'), pack, nil
}

// declaredReviewerBlock is the agent block of a declared seat. The permission
// sub-blocks are scaffolds the canonical emitter overwrites from the pack
// returned by applyRosterToConfig; the model key is applied separately.
func declaredReviewerBlock(id string) map[string]any {
	slot := strings.TrimPrefix(id, resolver.ReviewerAgentPrefix)
	return map[string]any{
		"description": fmt.Sprintf("Declared reviewer seat %s of commit-reviewer cluster", slot),
		"mode":        "subagent",
		"hidden":      true,
		"prompt":      sharedLeafPromptRef,
		"temperature": 0.1,
		"permission": map[string]any{
			"edit":     string(permconfig.Deny),
			"webfetch": string(permconfig.Deny),
			"task":     map[string]any{"*": string(permconfig.Deny)},
			"bash":     map[string]any{"*": string(permconfig.Deny)},
		},
	}
}

// applySeatModel writes the seat's model binding into its agent block.
//
//   - literal model string      -> "model": "<string>"
//   - non-empty legacy selector -> "model": "{file:./<selector>}" (today's form)
//   - unresolved, fallback NOT selected -> "model": "{file:./<legacy selector dir>/<id>}"
//     (today's form, so the seat keeps today's refusal behaviour until a
//     model is configured)
//   - unresolved, fallback selected     -> NO `model` key: the seat inherits
//     the calling session's model
//
// The deletion is safe only because both review consumers (the orchestrator
// prompt and the reference loader) read the compiled roster and disclose an
// inherited seat by ID (Decision 7.2: never present a single-model seat as a
// multi-model review). The alternative — keeping the {file:...} reference —
// would be the dangerous form here: an empty selector normalizes at OpenCode
// config load to NO model key, i.e. the same silent inheritance WITHOUT
// disclosure, while the file-based preflight would still claim a refusal.
// Every reference that IS emitted is never dangling: seedAgentModelDefaults
// seeds each {file:./.local/config/agent-model/...} selector it finds in the
// emitted config as an empty file, and a legacy-selector binding names a file
// that already exists non-empty.
func applySeatModel(block map[string]any, seat resolver.Seat, sessionModelFallback bool) {
	if ref, ok := resolver.EmittedModelRef(seat, sessionModelFallback); ok {
		block["model"] = ref
		return
	}
	// An inherited seat carries no model key at all. A shipped seat's
	// template block ships exactly one — the unresolved {file:...} reference
	// the delete removes; a declared seat's block never had one.
	delete(block, "model")
}
