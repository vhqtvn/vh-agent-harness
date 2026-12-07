// Golden reference-ledger table for gates 3-4. Rows 1-49 (type, importer,
// provider, presence-only, symbols) were generated once from the O3
// conformance packet's machine artifact (harness ledger.json; the packet
// and its generator were session-local — re-audit is manual against the
// packet record, per the S1' closeout inventory).
//
// Provenance: packet harness ledger.json (reference G32 scanner output,
// independently audited in packet A), packet commit d4ae991.
// ledger.json sha256: e269aca4a68decc74aba6b12d381f107c4fb545478100a90778033df33076f4e
// Edge count: 49 (packet C L-join 17/22/10); row 50 appended 2026-12-06.
//
// The Line/SpecLine SPAN columns (cascade-3 t1c-F1 hardening) were NOT in
// the packet artifact: they are derived from the successor parser at the
// fixture-hardening batch slice (decl-keyword line -> specifier-string
// line of the importer-side declaration; multi-line import lists carry
// differing values by construction). They pin the parser's span recorder
// against drift: an off-by-one line change fails gate 3 even when the
// edge set is unchanged. Rows are ordered deterministically
// (type, importer, provider); symbols within a row are sorted — gate 3
// compares edge-key MULTISETS, so row order and symbol order are not
// load-bearing.
package eslink

// goldenEdges is the frozen 50-edge reference ledger (gate 3 baseline /
// gate 4 pin). Each row: type, importer, provider, presence-only,
// symbols, and the importer-side source span (Line/SpecLine).
var goldenEdges = []goldenEdge{
	{Type: "import", Importer: ".opencode/plugins/auto-gate-live.js", Provider: ".opencode/plugins/auto-gate-scrub.js", Presence: false, Symbols: []string{"scrubCredentials", "scrubTruncate", "truncate"}, Line: 51, SpecLine: 51},
	{Type: "import", Importer: ".opencode/plugins/auto-gate-live.js", Provider: ".opencode/plugins/auto-gate-verdict.js", Presence: false, Symbols: []string{"decidePermission"}, Line: 50, SpecLine: 50},
	{Type: "import", Importer: ".opencode/plugins/auto-tool-gate.js", Provider: ".opencode/plugins/auto-gate-live.js", Presence: false, Symbols: []string{"decideLive", "serializeTranscript"}, Line: 162, SpecLine: 162},
	{Type: "import", Importer: ".opencode/plugins/auto-tool-gate.js", Provider: ".opencode/plugins/auto-gate-scrub.js", Presence: false, Symbols: []string{"REASON_NONE", "REASON_SUPPRESSED", "admitReason", "scrubTruncate"}, Line: 175, SpecLine: 180},
	{Type: "import", Importer: ".opencode/plugins/auto-tool-gate.js", Provider: ".opencode/plugins/auto-gate-tiered.js", Presence: false, Symbols: []string{"aggregateLeafOutcomes", "normalizeLeafOutcome"}, Line: 189, SpecLine: 192},
	{Type: "import", Importer: ".opencode/plugins/auto-tool-gate.js", Provider: ".opencode/plugins/auto-gate-verdict.js", Presence: false, Symbols: []string{"decidePermission"}, Line: 156, SpecLine: 156},
	{Type: "import", Importer: ".opencode/plugins/coordination-hints.js", Provider: ".opencode/scripts/coordination-hints-lib.js", Presence: false, Symbols: []string{"buildCoordinationHintMessages", "buildRepetitionHint", "normalizeCommandIdentity"}, Line: 1, SpecLine: 5},
	{Type: "import", Importer: ".opencode/plugins/pause-new-work.js", Provider: ".opencode/scripts/pause-new-work.js", Presence: false, Symbols: []string{"formatRefusal", "isBlockedDispatchCommand", "readPauseState"}, Line: 57, SpecLine: 57},
	{Type: "import", Importer: ".opencode/plugins/session-progress.js", Provider: ".opencode/scripts/session-progress-config.js", Presence: false, Symbols: []string{"loadConfig", "loadUserJudgeConfig", "mergeUserJudgeConfig", "needsAgentAttribution", "resolveModeForAgent"}, Line: 41, SpecLine: 47},
	{Type: "import", Importer: ".opencode/plugins/session-progress.js", Provider: ".opencode/scripts/session-progress-judge.js", Presence: false, Symbols: []string{"judgeTarget", "runJudge"}, Line: 64, SpecLine: 64},
	{Type: "import", Importer: ".opencode/plugins/session-progress.js", Provider: ".opencode/scripts/session-progress-policy.js", Presence: false, Symbols: []string{"OWN_DENIAL_MARKER", "attachAssistantExcerpt", "boundRing", "buildDenyReason", "buildJudgePacket", "classifyHistoryPart", "computeSignature", "evaluateMechanical", "evaluateSemantic", "isPollingExemptCommand", "leaseConsume", "leaseDecision", "shortId", "spendGateOpen"}, Line: 48, SpecLine: 63},
	{Type: "import", Importer: ".opencode/plugins/session-state.js", Provider: ".opencode/scripts/state-lib.js", Presence: false, Symbols: []string{"StateError", "buildCompactionContext", "ensureSessionBinding"}, Line: 4, SpecLine: 8},
	{Type: "import", Importer: ".opencode/plugins/shell-guard-core.js", Provider: ".opencode/repo-configs/allowed-commands.js", Presence: false, Symbols: []string{"COMMANDS", "GIT_MUTATION_VERBS"}, Line: 50, SpecLine: 50},
	// Row 50, appended 2026-12-06 (git-mutation-bypass narrowing): the
	// plugin's mutation-slip guards import the exported regex of the rule's
	// bare read-only list carve-out directly from the core rules module, the
	// same way they import GIT_MUTATION_VERBS from allowed-commands.js.
	// Re-derived from the new bytes with a temporary probe before the pin
	// was touched; it was the only ledger delta (see the twenty-fifth move
	// above pinnedCorpusDigest in corpus_test.go). On 2026-12-07 the
	// plugin's header comment grew by three lines above its imports, so
	// this row and the plugin's two older rows moved by +3 (55-55 here,
	// 51-51 and 50-50); re-derived the same way (last move, same file).
	{Type: "import", Importer: ".opencode/plugins/shell-guard-core.js", Provider: ".opencode/repo-configs/forbidden-patterns.core.js", Presence: false, Symbols: []string{"GIT_READONLY_LIST_FORM_RE"}, Line: 55, SpecLine: 55},
	{Type: "import", Importer: ".opencode/plugins/shell-guard-core.js", Provider: ".opencode/repo-configs/forbidden-patterns.js", Presence: false, Symbols: []string{"FORBIDDEN_PATTERNS"}, Line: 51, SpecLine: 51},
	{Type: "import", Importer: ".opencode/plugins/shell-guard.js", Provider: ".opencode/plugins/shell-guard-core.js", Presence: false, Symbols: []string{"SKIP_COMMIT_GATE_RE", "evaluate", "id", "isEnvPrefixedDevShExec", "isGateWrapperInDevShExec", "repoRoot", "resolveReadPath", "shouldSuppressForbidden", "stripLeadingEnvVars", "stripLeadingEnvVarsFromString", "unquoteToken", "walkGitGlobals"}, Line: 45, SpecLine: 59},
	{Type: "import", Importer: ".opencode/plugins/shell-guard/eval.js", Provider: ".opencode/plugins/shell-guard-core.js", Presence: false, Symbols: []string{"evaluate"}, Line: 33, SpecLine: 33},
	{Type: "import", Importer: ".opencode/repo-configs/forbidden-patterns.core.js", Provider: ".opencode/repo-configs/allowed-commands.js", Presence: false, Symbols: []string{"GIT_MUTATION_VERBS"}, Line: 70, SpecLine: 70},
	{Type: "import", Importer: ".opencode/repo-configs/forbidden-patterns.js", Provider: ".opencode/repo-configs/forbidden-patterns.core.js", Presence: false, Symbols: []string{"FORBIDDEN_PATTERNS"}, Line: 25, SpecLine: 25},
	{Type: "import", Importer: ".opencode/scripts/approve-plan.js", Provider: ".opencode/scripts/state-lib.js", Presence: false, Symbols: []string{"StateError", "approveDraft", "printJson", "resolveCliSessionID"}, Line: 1, SpecLine: 6},
	{Type: "import", Importer: ".opencode/scripts/coordination-hints-lib.js", Provider: ".opencode/scripts/complexity-signal-lib.js", Presence: false, Symbols: []string{"countLines", "eligible", "loadPolicy"}, Line: 3, SpecLine: 7},
	{Type: "import", Importer: ".opencode/scripts/draft-plan.js", Provider: ".opencode/scripts/state-lib.js", Presence: false, Symbols: []string{"StateError", "printJson", "resolveCliSessionID", "saveDraft"}, Line: 2, SpecLine: 7},
	{Type: "import", Importer: ".opencode/scripts/plan-adopt.js", Provider: ".opencode/scripts/state-lib.js", Presence: false, Symbols: []string{"StateError", "adoptPlan", "printJson", "resolveCliSessionID"}, Line: 1, SpecLine: 6},
	{Type: "import", Importer: ".opencode/scripts/plan-list.js", Provider: ".opencode/scripts/state-lib.js", Presence: false, Symbols: []string{"StateError", "humanPlanList", "listPlans", "loadSessionIndex", "printJson", "resolveCliSessionID"}, Line: 1, SpecLine: 8},
	{Type: "import", Importer: ".opencode/scripts/plan-resolve.js", Provider: ".opencode/scripts/state-lib.js", Presence: false, Symbols: []string{"StateError", "printJson", "resolveCliSessionID", "resolvePlan"}, Line: 1, SpecLine: 6},
	{Type: "import", Importer: ".opencode/scripts/plan-save.js", Provider: ".opencode/scripts/state-lib.js", Presence: false, Symbols: []string{"StateError", "printJson", "resolveCliSessionID", "savePlan"}, Line: 2, SpecLine: 7},
	{Type: "import", Importer: ".opencode/scripts/session-bind.js", Provider: ".opencode/scripts/state-lib.js", Presence: false, Symbols: []string{"StateError", "bindSessionName", "printJson", "resolveCliSessionID"}, Line: 1, SpecLine: 6},
	{Type: "import", Importer: ".opencode/scripts/session-current.js", Provider: ".opencode/scripts/state-lib.js", Presence: false, Symbols: []string{"StateError", "currentSessionBinding", "printJson", "resolveCliSessionID"}, Line: 1, SpecLine: 6},
	{Type: "import", Importer: ".opencode/scripts/session-progress-judge.js", Provider: ".opencode/scripts/session-progress-policy.js", Presence: false, Symbols: []string{"validateVerdict"}, Line: 31, SpecLine: 31},
	{Type: "import", Importer: ".opencode/scripts/state-lib.js", Provider: ".opencode/scripts/f3-design-readiness.js", Presence: false, Symbols: []string{"computeDesignDigest", "validateF3DesignReadiness"}, Line: 5, SpecLine: 8},
	{Type: "import", Importer: ".opencode/scripts/state-lib.js", Provider: ".opencode/scripts/pause-new-work.js", Presence: false, Symbols: []string{"formatRefusal", "readPauseState"}, Line: 13, SpecLine: 13},
	{Type: "import", Importer: ".opencode/scripts/state-lib.js", Provider: ".opencode/scripts/rewrite-parity-validate.js", Presence: false, Symbols: []string{"extractAllRewriteParityBlocks", "validateRewriteParityCompletion"}, Line: 9, SpecLine: 12},
	{Type: "import", Importer: ".opencode/scripts/verify-chunk-timeout-backstop.js", Provider: ".opencode/plugins/chunk-timeout-backstop.js", Presence: false, Symbols: []string{"DEFAULT_CHUNK_TIMEOUT_MS", "applyChunkTimeoutBackstop", "server"}, Line: 30, SpecLine: 34},
	{Type: "import", Importer: ".opencode/scripts/verify-coordination-hints.js", Provider: ".opencode/plugins/coordination-hints.js", Presence: false, Symbols: []string{"server"}, Line: 11, SpecLine: 11},
	{Type: "import", Importer: ".opencode/scripts/verify-coordination-hints.js", Provider: ".opencode/scripts/complexity-signal-lib.js", Presence: false, Symbols: []string{"computeSignal", "countLines", "eligible", "parsePolicy", "sortSignals"}, Line: 12, SpecLine: 18},
	{Type: "import", Importer: ".opencode/scripts/verify-coordination-hints.js", Provider: ".opencode/scripts/coordination-hints-lib.js", Presence: false, Symbols: []string{"DEFAULT_PRODUCT_PREFIXES", "buildCoordinationHintMessages", "buildRepetitionHint", "normalizeCommandIdentity", "parseProductPrefixes"}, Line: 4, SpecLine: 10},
	{Type: "import", Importer: ".opencode/scripts/verify-coordinator-adoption-marker.js", Provider: ".opencode/scripts/state-lib.js", Presence: false, Symbols: []string{"bindSessionName", "repoRoot", "updateCoordinationTaskMetadata"}, Line: 20, SpecLine: 24},
	{Type: "import", Importer: ".opencode/scripts/verify-f3-authoring-surfaces.js", Provider: ".opencode/scripts/f3-design-readiness.js", Presence: false, Symbols: []string{"F3_ADVERSARIAL_VERDICTS", "F3_HAZARD_CLASSES", "F3_REASON_CODES", "F3_REQUIRED_FIELDS", "F3_SECONDARY_AUTHORITY_DISPOSITIONS"}, Line: 53, SpecLine: 59},
	{Type: "import", Importer: ".opencode/scripts/verify-f3-design-readiness.js", Provider: ".opencode/scripts/f3-design-readiness.js", Presence: false, Symbols: []string{"F3_REASON_CODES", "computeDesignDigest", "validateF3DesignReadiness"}, Line: 17, SpecLine: 21},
	{Type: "import", Importer: ".opencode/scripts/verify-f3-dispatch-backstop.js", Provider: ".opencode/scripts/state-lib.js", Presence: false, Symbols: []string{"StateError", "activateCoordinationTask", "approveDraft", "bindSessionName", "computePlanDesignDigest", "computeTaskDesignDigest", "ensureSessionBinding", "readCoordinationTask", "readyCoordinationTask", "repoRoot", "resolvePlan", "saveCoordinationTask", "saveDraft"}, Line: 21, SpecLine: 35},
	{Type: "import", Importer: ".opencode/scripts/verify-f3-plan-approve.js", Provider: ".opencode/scripts/state-lib.js", Presence: false, Symbols: []string{"StateError", "approveDraft", "bindSessionName", "computePlanDesignDigest", "ensureSessionBinding", "listPlans", "readDraft", "repoRoot", "saveDraft"}, Line: 15, SpecLine: 25},
	{Type: "import", Importer: ".opencode/scripts/verify-f3-task-ready.js", Provider: ".opencode/scripts/state-lib.js", Presence: false, Symbols: []string{"StateError", "activateCoordinationTask", "bindSessionName", "computeTaskDesignDigest", "readCoordinationTask", "readyCoordinationTask", "repoRoot", "saveCoordinationTask"}, Line: 13, SpecLine: 22},
	{Type: "import", Importer: ".opencode/scripts/verify-recurrence-dedup.js", Provider: ".opencode/scripts/state-lib.js", Presence: false, Symbols: []string{"bindSessionName", "repoRoot", "saveCoordinationTask"}, Line: 50, SpecLine: 54},
	{Type: "import", Importer: ".opencode/scripts/verify-session-state.js", Provider: ".opencode/scripts/state-lib.js", Presence: false, Symbols: []string{"StateError", "adoptPlan", "appendDecision", "appendWorkstreamNote", "approveDraft", "bindSessionName", "buildCompactionContext", "cleanupArtifacts", "clearWorkstream", "computePlanDesignDigest", "ensureSessionBinding", "getCurrentSessionContext", "getSessionMemoryOverview", "getWorkstreamOverview", "initSessionMemory", "initWorkstreamMemory", "listPlans", "readCheckpoint", "readTaskContract", "recordArtifact", "recordArtifacts", "repoRoot", "resolvePaths", "resolvePlan", "saveCheckpoint", "saveDraft", "saveHandoff", "saveTaskContract", "writeWorkstreamFile"}, Line: 3, SpecLine: 33},
	{Type: "import", Importer: ".opencode/scripts/verify-skill-proposals.js", Provider: ".opencode/scripts/state-lib.js", Presence: false, Symbols: []string{"StateError", "bindSessionName", "deleteSkillProposal", "listSkillProposals", "readSkillProposal", "repoRoot", "saveSkillProposal", "setSkillProposalStatus"}, Line: 25, SpecLine: 34},
	{Type: "import", Importer: ".opencode/scripts/verify-skill-sentinel.js", Provider: ".opencode/plugins/session-state.js", Presence: false, Symbols: []string{"compareSkillFingerprint", "computeSkillFingerprint", "hashSkillAggregate", "server"}, Line: 25, SpecLine: 30},
	{Type: "import", Importer: ".opencode/scripts/verify-state-validation.js", Provider: ".opencode/scripts/state-lib.js", Presence: false, Symbols: []string{"StateError", "bindSessionName", "ensureCoordinationTaskCoreFields", "repoRoot", "reviewCoordinationTask", "saveCoordinationTask"}, Line: 16, SpecLine: 23},
	// Re-derived 2026-11-24: the shipped task-registry verifier now imports
	// restageCoordinationTask (its own line, sorted after repoRoot) to run
	// the restage contract matrix through the public route, so the symbol
	// list gained one entry and the specifier moved from line 22 to line 23
	// (Line stays 5). Same importer/provider edge; the reference-ledger row
	// count is still 49.
	{Type: "import", Importer: ".opencode/scripts/verify-task-registry.js", Provider: ".opencode/scripts/state-lib.js", Presence: false, Symbols: []string{"StateError", "activateCoordinationTask", "bindSessionName", "collectDecisionItems", "computeTaskDesignDigest", "deleteCoordinationTask", "listCoordinationTasks", "readCoordinationTask", "readyCoordinationTask", "repairCoordinationTask", "repoRoot", "restageCoordinationTask", "reviewCoordinationTask", "saveCoordinationTask", "saveCoordinationTaskCloseout", "saveSkillProposal", "updateCoordinationTaskMetadata"}, Line: 5, SpecLine: 23},
	{Type: "import", Importer: ".opencode/tools/plan-state.js", Provider: ".opencode/scripts/state-lib.js", Presence: false, Symbols: []string{"StateError", "activateCoordinationTask", "adoptPlan", "appendDecision", "appendWorkstreamNote", "approveDraft", "bindSessionName", "bindWorkstream", "cleanupArtifacts", "clearWorkstream", "deleteCoordinationTask", "deleteSkillProposal", "getCurrentSessionContext", "getSessionMemoryOverview", "getWorkstreamOverview", "initSessionMemory", "initWorkstreamMemory", "listCoordinationTasks", "listPlans", "listSkillProposals", "readCheckpoint", "readCoordinationTask", "readDraft", "readSkillProposal", "readTaskContract", "readyCoordinationTask", "recordArtifact", "recordArtifacts", "repairCoordinationTask", "resolvePaths", "resolvePlan", "restageCoordinationTask", "reviewCoordinationTask", "saveCheckpoint", "saveCoordinationTask", "saveCoordinationTaskCloseout", "saveDraft", "saveHandoff", "savePlan", "saveSkillProposal", "saveTaskContract", "setSkillProposalStatus", "updateCoordinationTaskMetadata", "writeSessionMemoryFile", "writeWorkstreamFile"}, Line: 2, SpecLine: 48},
	{Type: "reexport", Importer: ".opencode/repo-configs/forbidden-patterns.js", Provider: ".opencode/repo-configs/forbidden-patterns.core.js", Presence: false, Symbols: []string{"GIT_MUTATION_VERBS"}, Line: 32, SpecLine: 32},
}
