package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	corpus "github.com/vhqtvn/vh-agent-harness"
	"github.com/vhqtvn/vh-agent-harness/internal/originhash"
	"github.com/vhqtvn/vh-agent-harness/internal/ownership"
	"github.com/vhqtvn/vh-agent-harness/internal/renderstate"
	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
	"github.com/vhqtvn/vh-agent-harness/internal/substrate"
)

// leafPromptPath is the absolute path of the generated body-only leaf prompt
// in a scratch root.
func leafPromptPath(root string) string {
	return filepath.Join(root, filepath.FromSlash(resolver.LeafPromptRelPath))
}

// assertLeafPromptIsLeafBody pins the single-source-of-truth invariant on a
// live tree: the generated body-only file is exactly the body of the RENDERED
// leaf prompt (what the shipped seat loads), so a declared seat and a shipped
// seat receive the same prompt body.
func assertLeafPromptIsLeafBody(t *testing.T, root string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(resolver.LeafPromptSourceRelPath)))
	if err != nil {
		t.Fatalf("read the rendered leaf prompt: %v", err)
	}
	got, err := os.ReadFile(leafPromptPath(root))
	if err != nil {
		t.Fatalf("the body-only leaf prompt must be written when a declared seat is registered: %v", err)
	}
	if want := resolver.LeafPromptBody(raw); !bytes.Equal(got, want) {
		t.Errorf("the body-only leaf prompt must equal the rendered leaf prompt body byte for byte; got %d bytes, want %d", len(got), len(want))
	}
	if bytes.HasPrefix(got, []byte("---")) {
		t.Errorf("the body-only leaf prompt must not carry the frontmatter block")
	}
}

func leafPromptLedgerEntry(t *testing.T, root string) (string, bool) {
	t.Helper()
	store, err := originhash.Read(root)
	if err != nil {
		t.Fatalf("read the origin-hash store: %v", err)
	}
	return store.Lookup(resolver.LeafPromptRelPath)
}

// TestSeamRoster_BodyOnlyLeafPrompt follows the generated body-only leaf
// prompt through its ACTIVE life at the seam: absent for a never-opted-in
// install and for a compiled roster with no declared seat; derived from the
// rendered leaf prompt when a declared seat is registered; re-derived over a
// hand edit. The dormant life — a copy retained, never removed, once no
// declared seat is registered — is TestSeamRoster_RetainedLeafPrompt. A
// declared seat's {file:} reference must never resolve to a file that begins
// with the YAML frontmatter block, and must never dangle.
func TestSeamRoster_BodyOnlyLeafPrompt(t *testing.T) {
	t.Run("never opted in", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		seamInstallInto(t, root)
		if _, err := os.Stat(leafPromptPath(root)); !os.IsNotExist(err) {
			t.Fatalf("a never-opted-in install must not write the body-only leaf prompt: %v", err)
		}
		var err error
		var out string
		stderr := captureStderr(t, func() { out, err = seamUpdateOut(t, root) })
		if err != nil {
			t.Fatalf("update: %v\n%s", err, out)
		}
		if _, err := os.Stat(leafPromptPath(root)); !os.IsNotExist(err) {
			t.Errorf("an update on a never-opted-in install must not write the body-only leaf prompt: %v", err)
		}
		if strings.Contains(out+stderr, resolver.LeafPromptRelPath) {
			t.Errorf("a never-opted-in render must not mention the body-only leaf prompt; out:\n%s\nstderr:\n%s", out, stderr)
		}
		if _, recorded := leafPromptLedgerEntry(t, root); recorded {
			t.Errorf("no ledger entry must be recorded for a file the harness never wrote")
		}
	})

	t.Run("compiled roster without a declared seat", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		out := adoptRoster(t, root, "", "")
		if !rosterArtifactExists(root) {
			t.Fatalf("fixture guard: the roster must be compiled")
		}
		if _, err := os.Stat(leafPromptPath(root)); !os.IsNotExist(err) {
			t.Errorf("a compiled roster with no declared seat must not write the body-only leaf prompt: %v", err)
		}
		if strings.Contains(out, resolver.LeafPromptRelPath) {
			t.Errorf("no declared seat, no mention of the body-only leaf prompt; out:\n%s", out)
		}
		// Doctor is judged after a second update: the adoptRoster fixture
		// (full-recipe install, then a stripped profile) leaves opencode.jsonc
		// drifted-vs-render after its FIRST update, with or without a declared
		// seat — a fixture artifact, not a property of this path.
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("second update: %v\n%s", err, out)
		}
		if _, err := os.Stat(leafPromptPath(root)); !os.IsNotExist(err) {
			t.Errorf("a compiled roster with no declared seat must not write the body-only leaf prompt: %v", err)
		}
		if section := doctorSection(seamDoctorOut(t, root), "managed-drift"); !strings.Contains(section, "in sync") || strings.Contains(section, "FAIL") {
			t.Errorf("doctor must be clean with no declared seat; managed-drift section:\n%s", section)
		}
	})

	// The five-seat fence (at most five ACTIVE leaves) leaves room for ONE
	// declared seat beside the four active shipped ones; a second declared
	// seat needs a shipped seat held out.
	const oneDeclared = `{ "reviewers": { "commit-reviewer-sec-audit": {} } }` + "\n"
	const oneInactiveDeclared = `{ "reviewers": { "commit-reviewer-sec-audit": { "active": false } } }` + "\n"
	const twoDeclared = `{ "reviewers": { "commit-reviewer-d": { "active": false }, "commit-reviewer-sec-audit": {}, "commit-reviewer-perf-lens": {} } }` + "\n"
	const twoDeclaredOneLeft = `{ "reviewers": { "commit-reviewer-d": { "active": false }, "commit-reviewer-perf-lens": {} } }` + "\n"

	for _, tc := range []struct {
		name string
		body string
	}{
		{"declared seat", oneDeclared},
		{"inactive declared seat", oneInactiveDeclared},
	} {
		t.Run(tc.name+" is registered", func(t *testing.T) {
			root := t.TempDir()
			isolateUserRoster(t)
			writeRepoRoster(t, root, tc.body)
			adoptRoster(t, root, "", "")

			assertLeafPromptIsLeafBody(t, root)
			if _, recorded := leafPromptLedgerEntry(t, root); !recorded {
				t.Errorf("the harness wrote the body-only leaf prompt: its origin hash must be in the ledger")
			}
			// Every DECLARED block points at the generated file — active or
			// not, since each is registered as a hidden subagent with a
			// prompt; every shipped seat still points at its own leaf file,
			// which opencode loads as a body. The artifact is the authority
			// on which is which.
			declared := map[string]bool{}
			for _, seat := range readRosterArtifact(t, root).Roster.Seats {
				declared[seat.ID] = seat.Declared
			}
			if len(declared) == 0 {
				t.Fatalf("fixture guard: the artifact must list seats")
			}
			blocks := readAgentBlocks(t, root)
			for id, isDeclared := range declared {
				block, ok := blocks[id]
				if !ok {
					if isDeclared {
						t.Errorf("declared seat %s must be registered", id)
					}
					continue
				}
				want := "{file:.opencode/agents/" + id + ".md}"
				if isDeclared {
					want = "{file:" + resolver.LeafPromptRelPath + "}"
				}
				if block.Prompt != want {
					t.Errorf("agent %s (declared=%v) must reference %s; got %q", id, isDeclared, want, block.Prompt)
				}
			}
			// A second update is a no-op for the file (re-derived, same
			// bytes) and leaves doctor clean.
			if out, err := seamUpdateOut(t, root); err != nil {
				t.Fatalf("second update: %v\n%s", err, out)
			}
			assertLeafPromptIsLeafBody(t, root)
			if section := doctorSection(seamDoctorOut(t, root), "managed-drift"); !strings.Contains(section, "in sync") || strings.Contains(section, "FAIL") {
				t.Errorf("doctor must be clean with the body-only leaf prompt staged; managed-drift section:\n%s", section)
			}
			rep, err := computeSeamDrift(root)
			if err != nil {
				t.Fatalf("compute seam drift: %v", err)
			}
			if !slices.Contains(rep.ok, resolver.LeafPromptRelPath) || slices.Contains(rep.drifted, resolver.LeafPromptRelPath) || slices.Contains(rep.missing, resolver.LeafPromptRelPath) || slices.Contains(rep.unexpected, resolver.LeafPromptRelPath) {
				t.Errorf("the staged body-only leaf prompt must be ok — neither drifted, missing, nor unexpected; drifted=%v missing=%v leaf-in-ok=%v", rep.drifted, rep.missing, slices.Contains(rep.ok, resolver.LeafPromptRelPath))
			}
			// Inventory: the generated path is platform_managed when staged.
			_, eff, staged, _, err := seamInventory(root)
			if err != nil {
				t.Fatalf("seam inventory: %v", err)
			}
			entry, ok := eff[resolver.LeafPromptRelPath]
			if !ok || entry.Class != ownership.ClassPlatformManaged {
				t.Errorf("the staged body-only leaf prompt must be classified platform_managed; got %+v (ok=%v)", entry, ok)
			}
			if !slices.Contains(staged, resolver.LeafPromptRelPath) {
				t.Errorf("the staged list must carry the body-only leaf prompt; got %v", staged)
			}
		})
	}

	t.Run("hand edit is overwritten", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		writeRepoRoster(t, root, oneDeclared)
		adoptRoster(t, root, "", "")
		if err := os.WriteFile(leafPromptPath(root), []byte("hand edit\n"), 0o644); err != nil {
			t.Fatalf("plant the hand edit: %v", err)
		}
		if section := doctorSection(seamDoctorOut(t, root), "managed-drift"); !strings.Contains(section, "FAIL") || !strings.Contains(section, resolver.LeafPromptRelPath) {
			t.Errorf("doctor must FAIL managed-drift on a hand-edited body-only leaf prompt and name it; section:\n%s", section)
		}
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("update over a hand edit: %v\n%s", err, out)
		}
		assertLeafPromptIsLeafBody(t, root)
		if section := doctorSection(seamDoctorOut(t, root), "managed-drift"); !strings.Contains(section, "in sync") || strings.Contains(section, "FAIL") {
			t.Errorf("doctor must be clean after the update; managed-drift section:\n%s", section)
		}
	})
}

// stagedLeafPromptDefaults is the ownership map of a render that stages the
// body-only leaf prompt and nothing else: what stageLeafPrompt needs from the
// render when a test calls it directly (a fresh map every call, as in the
// render itself).
func stagedLeafPromptDefaults(t *testing.T) ownership.ModuleDefaults {
	t.Helper()
	defaults, err := seamOwnershipDefaults(nil, nil, true)
	if err != nil {
		t.Fatalf("seamOwnershipDefaults: %v", err)
	}
	return defaults
}

// TestStageLeafPrompt is the unit table of the staging step itself, on a
// target that has no live leaf prompt and no recorded origin — the plan
// seeds the rendered copy, so the copy is derived from it. The live-source
// rule itself (a preserved consumer edit, an overwritten or deleted live
// file, an unreadable one) is pinned at the seam below
// (TestSeamRoster_DeclaredSeatFollowsLiveLeafPrompt).
func TestStageLeafPrompt(t *testing.T) {
	const leaf = "---\ndescription: seat a\n---\n\nBody line 1.\n---\nBody line 2.\n"
	declared := &rosterCompile{roster: &resolver.CompiledRoster{Seats: []resolver.Seat{
		{ID: "commit-reviewer-a"}, {ID: "commit-reviewer-sec-audit", Declared: true, DeclaredBy: "repo"},
	}}}
	shipped := &rosterCompile{roster: &resolver.CompiledRoster{Seats: []resolver.Seat{{ID: "commit-reviewer-a"}}}}
	defaults := stagedLeafPromptDefaults(t)

	writeLeaf := func(t *testing.T, staging, body string) {
		t.Helper()
		src := filepath.Join(staging, filepath.FromSlash(resolver.LeafPromptSourceRelPath))
		if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(src, []byte(body), 0o644); err != nil {
			t.Fatalf("write the leaf: %v", err)
		}
	}

	t.Run("no declared seat stages nothing", func(t *testing.T) {
		for _, rc := range []*rosterCompile{nil, shipped, {}} {
			staging := t.TempDir()
			writeLeaf(t, staging, leaf)
			if err := stageLeafPrompt(t.TempDir(), staging, rc, defaults); err != nil {
				t.Fatalf("stageLeafPrompt: %v", err)
			}
			if _, err := os.Stat(leafPromptPath(staging)); !os.IsNotExist(err) {
				t.Errorf("no declared seat (rc=%v): the body-only leaf prompt must not be staged: %v", rc, err)
			}
		}
	})

	t.Run("a declared seat gets exactly the body", func(t *testing.T) {
		staging := t.TempDir()
		writeLeaf(t, staging, leaf)
		if err := stageLeafPrompt(t.TempDir(), staging, declared, defaults); err != nil {
			t.Fatalf("stageLeafPrompt: %v", err)
		}
		got, err := os.ReadFile(leafPromptPath(staging))
		if err != nil {
			t.Fatalf("read the staged body-only leaf prompt: %v", err)
		}
		if want := "\nBody line 1.\n---\nBody line 2.\n"; string(got) != want {
			t.Errorf("the staged file must be the body below the leading frontmatter, byte for byte; got %q want %q", got, want)
		}
	})

	// The guard looks at the body AS DELIVERED — trimmed the way OpenCode
	// trims a `{file:}` prompt — but the file that is written is never
	// trimmed: a body that opens with blank lines, or with a byte-order
	// mark, is staged byte for byte, because what OpenCode delivers from it
	// is prose, not a fence.
	for _, tc := range []struct{ name, leaf, want string }{
		{"blank lines", "---\ndescription: seat a\n---\n\n\nBody line.\n", "\n\nBody line.\n"},
		{"spaces and a tab", "---\ndescription: seat a\n---\n \tBody line.\n", " \tBody line.\n"},
		{"a byte-order mark", "---\ndescription: seat a\n---\n\xEF\xBB\xBFBody line.\n", "\xEF\xBB\xBFBody line.\n"},
	} {
		t.Run("a body that opens with "+tc.name+" is staged byte for byte", func(t *testing.T) {
			staging := t.TempDir()
			writeLeaf(t, staging, tc.leaf)
			if err := stageLeafPrompt(t.TempDir(), staging, declared, defaults); err != nil {
				t.Fatalf("stageLeafPrompt: a body whose fence does not open the DELIVERED prompt must pass; %v", err)
			}
			if got, _ := os.ReadFile(leafPromptPath(staging)); string(got) != tc.want {
				t.Errorf("the staged file must be the body byte for byte, nothing trimmed; got %q want %q", got, tc.want)
			}
		})
	}

	// Fail closed: nothing is staged against a source the strip cannot turn
	// into a body — missing, empty, or MALFORMED (a fence that is not at byte
	// zero, an unterminated block, or a body that opens with a fence of its
	// own, which on the wire could not be told from the unstripped file).
	// "Opens with a fence" is judged on the body as OpenCode DELIVERS it:
	// blank lines, spaces, tabs or a byte-order mark in front of the fence
	// are trimmed off a `{file:}` prompt before a seat sees it, so they do
	// not keep the fence from opening the prompt (OpenCode 1.19.6,
	// config/variable.ts `substitute`: `.trim()`), and the refusal says
	// what stood in front. Unreachable with the shipped corpus; the rows
	// keep it that way.
	t.Run("fail closed", func(t *testing.T) {
		const fence = "opens with a frontmatter fence of its own"
		for _, tc := range []struct {
			name       string
			leaf       string
			wantErr    string
			wantErrToo string // a second phrase the error must carry ("" for none)
			wantErrNot string // a phrase the error must NOT carry ("" for none)
		}{
			{"missing source", "", "read the rendered leaf prompt", "", ""},
			{"frontmatter only", "---\ndescription: seat a\n---\n", "carries no body", "", ""},
			{"blank body", "---\ndescription: seat a\n---\n\n   \n", "carries no body", "", ""},
			{"BOM-prefixed", "\xEF\xBB\xBF---\ndescription: seat a\n---\nBody line.\n", "byte-order mark", "", ""},
			{"BOM-prefixed, no frontmatter at all", "\xEF\xBB\xBF# Title\nBody line.\n", "byte-order mark", "", ""},
			{"no frontmatter", "# Title\nBody line.\n", "does not open with a frontmatter fence", "", ""},
			{"unterminated block", "---\ndescription: seat a\nBody line.\n", "never closed", "", ""},
			{"fence not at byte zero", "\n---\ndescription: seat a\n---\nBody line.\n", "does not open with a frontmatter fence", "", ""},
			{"body opens with its own fence", "---\ndescription: seat a\n---\n---\nBody line.\n", fence, "", "behind"},
			// The fence behind whitespace OpenCode trims: the delivered
			// prompt opens with `---` all the same.
			{"body opens with its own fence behind one blank line", "---\ndescription: seat a\n---\n\n---\nBody line.\n", fence, "behind 1 blank line break(s)", ""},
			{"body opens with its own fence behind two blank lines (CRLF)", "---\ndescription: seat a\n---\n\r\n\r\n---\r\nBody line.\n", fence, "behind 2 blank line break(s)", "3 blank line"},
			{"body opens with its own fence behind spaces and tabs", "---\ndescription: seat a\n---\n \t \t---\nBody line.\n", fence, "behind 4 space(s) or tab(s)", ""},
			{"body opens with its own fence behind a blank line, spaces, tabs and a byte-order mark", "---\ndescription: seat a\n---\n \t\n\xEF\xBB\xBF---\nBody line.\n", fence, "behind 1 blank line break(s), 2 space(s) or tab(s), a byte-order mark", ""},
			{"body opens with its own fence behind a Unicode blank (no-break space)", "---\ndescription: seat a\n---\n\xC2\xA0---\nBody line.\n", fence, "1 other Unicode blank character(s)", ""},
			{"body is only a byte-order mark", "---\ndescription: seat a\n---\n\xEF\xBB\xBF\n", "carries no body", "", ""},
		} {
			staging := t.TempDir()
			if tc.leaf != "" {
				writeLeaf(t, staging, tc.leaf)
			}
			err := stageLeafPrompt(t.TempDir(), staging, declared, defaults)
			if err == nil {
				t.Errorf("%s: a declared seat must never be staged against a missing, empty or malformed prompt", tc.name)
				continue
			}
			for _, want := range []string{tc.wantErr, tc.wantErrToo} {
				if want != "" && !strings.Contains(err.Error(), want) {
					t.Errorf("%s: the error must say %q; got %v", tc.name, want, err)
				}
			}
			if tc.wantErrNot != "" && strings.Contains(err.Error(), tc.wantErrNot) {
				t.Errorf("%s: the error must not say %q; got %v", tc.name, tc.wantErrNot, err)
			}
			if !strings.Contains(err.Error(), resolver.LeafPromptSourceRelPath) {
				t.Errorf("%s: the error must name the rendered leaf prompt; got %v", tc.name, err)
			}
			if _, serr := os.Stat(leafPromptPath(staging)); !os.IsNotExist(serr) {
				t.Errorf("%s: nothing must be staged on failure: %v", tc.name, serr)
			}
		}
		// The shipped leaf prompt clears every guard: a declared seat stages.
		shipped, err := corpus.CoreFS.ReadFile(corpus.CoreDir + "/" + resolver.LeafPromptSourceRelPath)
		if err != nil {
			t.Fatalf("read the shipped leaf prompt: %v", err)
		}
		staging := t.TempDir()
		writeLeaf(t, staging, string(shipped))
		if err := stageLeafPrompt(t.TempDir(), staging, declared, defaults); err != nil {
			t.Fatalf("the shipped leaf prompt must pass the fail-closed guards: %v", err)
		}
		if got, _ := os.ReadFile(leafPromptPath(staging)); !bytes.Equal(got, resolver.LeafPromptBody(shipped)) {
			t.Errorf("the staged copy must be the shipped body")
		}
	})
}

// plantForeignLeafPrompt writes a file the harness did not generate (nothing
// records it in the origin-hash ledger) at the body-only leaf prompt path.
func plantForeignLeafPrompt(t *testing.T, root string) string {
	t.Helper()
	const foreign = "# not written by the harness\n"
	if err := os.MkdirAll(filepath.Dir(leafPromptPath(root)), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(leafPromptPath(root), []byte(foreign), 0o644); err != nil {
		t.Fatalf("plant the foreign file: %v", err)
	}
	if _, recorded := leafPromptLedgerEntry(t, root); recorded {
		t.Fatalf("fixture guard: the planted file must have no ledger entry")
	}
	return foreign
}

// TestSeamRoster_ForeignFileAtLeafPromptPath pins the ownership contract at
// first contact: a file at the generated path that the harness did not write
// (no origin-hash entry) is never silently replaced, and a declared seat is
// never registered against whatever it contains — update fails closed and
// names the path. A copy the harness DID write (ledger entry present) is
// regenerated as before, and an install with no declared seat never touches
// the path.
func TestSeamRoster_ForeignFileAtLeafPromptPath(t *testing.T) {
	const oneDeclared = `{ "reviewers": { "commit-reviewer-sec-audit": {} } }` + "\n"

	t.Run("foreign file plus a declared seat fails closed", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		seamInstallInto(t, root)
		// The compiler is opt-in: select it BEFORE the foreign file and the
		// declaration exist, so the declaration is the only thing the update
		// below has to react to.
		writeProfile(t, root, "profile: supervised\ncapabilities:\n  - core/review-roster\n")
		foreign := plantForeignLeafPrompt(t, root)
		writeRepoRoster(t, root, oneDeclared)

		var err error
		var out string
		stderr := captureStderr(t, func() { out, err = seamUpdateOut(t, root) })
		if got, _ := os.ReadFile(leafPromptPath(root)); string(got) != foreign {
			t.Errorf("BEFORE/AFTER probe — update must not touch a file it did not write; err=%v; file now %q (was %q)\nstdout:\n%s\nstderr:\n%s", err, got, foreign, out, stderr)
		}
		if err == nil {
			t.Fatalf("update must FAIL when a declared seat would use a file the harness did not write; stdout:\n%s\nstderr:\n%s", out, stderr)
		}
		if !strings.Contains(err.Error(), resolver.LeafPromptRelPath) {
			t.Errorf("the error must name the path; got %v", err)
		}
		for _, want := range []string{
			"not generated by the harness",
			"Remove or move the file aside by hand",
			"re-run `vh-agent-harness update`",
			// Both ways to adopt are named, and both work (the two remedy
			// rows below): by path, and through batch mode.
			"`vh-agent-harness accept-platform " + resolver.LeafPromptRelPath + "`",
			"`vh-agent-harness accept-platform --all`",
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the error must state %q; got %v", want, err)
			}
		}
		// The dry-run preview is the refusal the live run gives.
		withDryRun(t, true)
		dry, dryErr := seamUpdateOut(t, root)
		withDryRun(t, false)
		if dryErr == nil || !strings.Contains(dryErr.Error(), resolver.LeafPromptRelPath) {
			t.Errorf("update --dry-run must preview the same refusal; err=%v out:\n%s", dryErr, dry)
		}
		if got, _ := os.ReadFile(leafPromptPath(root)); string(got) != foreign {
			t.Errorf("update --dry-run must not touch the foreign file; got %q", got)
		}
		// Nothing of the declared seat reached the live tree.
		if _, recorded := leafPromptLedgerEntry(t, root); recorded {
			t.Errorf("a refused update must not record the foreign file as harness-written")
		}
		for id, block := range readAgentBlocks(t, root) {
			if strings.Contains(block.Prompt, resolver.LeafPromptRelPath) {
				t.Errorf("a refused update must not register a block against the foreign file; agent %s -> %q", id, block.Prompt)
			}
		}
		// doctor reports the same condition instead of promising an update.
		if section := doctorSection(seamDoctorOut(t, root), "managed-drift"); !strings.Contains(section, "FAIL") || !strings.Contains(section, resolver.LeafPromptRelPath) {
			t.Errorf("doctor must FAIL managed-drift and name the path; section:\n%s", section)
		}
	})

	t.Run("ledgered copy plus a declared seat is regenerated", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		writeRepoRoster(t, root, oneDeclared)
		adoptRoster(t, root, "", "")
		if err := os.WriteFile(leafPromptPath(root), []byte("hand edit\n"), 0o644); err != nil {
			t.Fatalf("plant the hand edit: %v", err)
		}
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("update over a ledgered copy: %v\n%s", err, out)
		}
		assertLeafPromptIsLeafBody(t, root)
	})

	// The two remedies the error names, each proven to work.
	t.Run("remedy: remove the foreign file by hand", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		seamInstallInto(t, root)
		writeProfile(t, root, "profile: supervised\ncapabilities:\n  - core/review-roster\n")
		plantForeignLeafPrompt(t, root)
		writeRepoRoster(t, root, oneDeclared)
		if out, err := seamUpdateOut(t, root); err == nil {
			t.Fatalf("fixture guard: update must refuse the foreign file; out:\n%s", out)
		}
		if err := os.Remove(leafPromptPath(root)); err != nil {
			t.Fatalf("remove by hand: %v", err)
		}
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("update after the removal: %v\n%s", err, out)
		}
		assertLeafPromptIsLeafBody(t, root)
	})

	t.Run("remedy: accept-platform adopts the file", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		seamInstallInto(t, root)
		writeProfile(t, root, "profile: supervised\ncapabilities:\n  - core/review-roster\n")
		plantForeignLeafPrompt(t, root)
		writeRepoRoster(t, root, oneDeclared)
		if out, err := seamUpdateOut(t, root); err == nil {
			t.Fatalf("fixture guard: update must refuse the foreign file; out:\n%s", out)
		}
		ap, aerr := seamAcceptPlatformOut(t, root, resolver.LeafPromptRelPath)
		if aerr != nil {
			t.Fatalf("accept-platform must take this path — the refusal names it as a remedy: %v\n%s", aerr, ap)
		}
		if !strings.Contains(ap, "unknown-baseline") {
			t.Errorf("a foreign file is an unknown-baseline stall for accept-platform; out:\n%s", ap)
		}
		assertLeafPromptIsLeafBody(t, root)
		if _, recorded := leafPromptLedgerEntry(t, root); !recorded {
			t.Errorf("accept-platform must record the origin entry of what it adopted")
		}
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("update after accept-platform: %v\n%s", err, out)
		}
		assertLeafPromptIsLeafBody(t, root)
		for id, block := range readAgentBlocks(t, root) {
			if id == "commit-reviewer-sec-audit" && block.Prompt != "{file:"+resolver.LeafPromptRelPath+"}" {
				t.Errorf("the declared seat must now reference the adopted copy; got %q", block.Prompt)
			}
		}
	})

	t.Run("never opted in leaves a foreign file alone", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		seamInstallInto(t, root)
		foreign := plantForeignLeafPrompt(t, root)
		var err error
		var out string
		stderr := captureStderr(t, func() { out, err = seamUpdateOut(t, root) })
		if err != nil {
			t.Fatalf("update: %v\n%s", err, out)
		}
		if got, _ := os.ReadFile(leafPromptPath(root)); string(got) != foreign {
			t.Errorf("no declared seat: the foreign file must stay untouched; got %q", got)
		}
		if strings.Contains(out+stderr, resolver.LeafPromptRelPath) {
			t.Errorf("no declared seat: the path is none of the render's business; out:\n%s\nstderr:\n%s", out, stderr)
		}
	})
}

// TestSeamRoster_DeclaredSeatFollowsLiveLeafPrompt pins the live-source rule
// of the body-only leaf prompt: it is derived from the leaf prompt that will
// be LIVE after the update — the apply plan's own outcome for the shipped
// leaf prompt — so a declared seat and a shipped seat always receive the
// same prompt body. The ownership layer preserves a consumer-edited
// `.opencode/agents/commit-reviewer-a.md` across updates; the copy follows it
// on every update. A plan that overwrites derives from the rendered leaf
// instead. A live file the plan keeps but that cannot be used is refused by
// name, never silently replaced by the rendered body.
func TestSeamRoster_DeclaredSeatFollowsLiveLeafPrompt(t *testing.T) {
	const oneDeclared = `{ "reviewers": { "commit-reviewer-sec-audit": {} } }` + "\n"
	leafSource := func(root string) string {
		return filepath.Join(root, filepath.FromSlash(resolver.LeafPromptSourceRelPath))
	}
	// renderedLeaf reads the RENDERED leaf prompt — the live file of a
	// settled fixture, which differs from the corpus file by its resolved
	// tokens.
	renderedLeaf := func(t *testing.T, root string) []byte {
		t.Helper()
		raw, err := os.ReadFile(leafSource(root))
		if err != nil {
			t.Fatalf("read the rendered leaf prompt: %v", err)
		}
		return raw
	}
	// editLeafSource writes the adopter's edit of the LIVE leaf prompt — a
	// marker line ahead of the shipped body, below the frontmatter — and
	// returns the edited bytes.
	editLeafSource := func(t *testing.T, root, marker string) []byte {
		t.Helper()
		raw, err := os.ReadFile(leafSource(root))
		if err != nil {
			t.Fatalf("read the live leaf prompt: %v", err)
		}
		body := resolver.LeafPromptBody(raw)
		edited := append(append([]byte{}, raw[:len(raw)-len(body)]...), []byte(marker)...)
		edited = append(edited, body...)
		if err := os.WriteFile(leafSource(root), edited, 0o644); err != nil {
			t.Fatalf("write the adopter's edit: %v", err)
		}
		return edited
	}
	assertCopyIs := func(t *testing.T, root string, src []byte, what string) {
		t.Helper()
		got, err := os.ReadFile(leafPromptPath(root))
		if err != nil {
			t.Fatalf("read the body-only leaf prompt: %v", err)
		}
		if want := resolver.LeafPromptBody(src); !bytes.Equal(got, want) {
			t.Errorf("the body-only leaf prompt must be the body of %s byte for byte; got %d bytes, want %d", what, len(got), len(want))
		}
	}
	assertDeclaredSeatReferencesCopy := func(t *testing.T, root string) {
		t.Helper()
		block, ok := readAgentBlocks(t, root)["commit-reviewer-sec-audit"]
		if !ok {
			t.Fatalf("fixture guard: the declared seat must be registered")
		}
		if want := "{file:" + resolver.LeafPromptRelPath + "}"; block.Prompt != want {
			t.Errorf("the declared seat must reference the body-only copy; got %q, want %q", block.Prompt, want)
		}
	}
	doctorClean := func(t *testing.T, root string) {
		t.Helper()
		if section := doctorSection(seamDoctorOut(t, root), "managed-drift"); !strings.Contains(section, "in sync") || strings.Contains(section, "FAIL") {
			t.Errorf("doctor must be clean when the copy follows the live leaf prompt; managed-drift section:\n%s", section)
		}
	}
	// settled adopts the roster with one declared seat and runs the second
	// update the fixture needs before doctor is judged.
	settled := func(t *testing.T) string {
		t.Helper()
		root := t.TempDir()
		isolateUserRoster(t)
		writeRepoRoster(t, root, oneDeclared)
		adoptRoster(t, root, "", "")
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("second update: %v\n%s", err, out)
		}
		assertLeafPromptIsLeafBody(t, root)
		return root
	}

	// copyBytes reads the live body-only copy, for a BEFORE/AFTER probe.
	copyBytes := func(t *testing.T, root string) []byte {
		t.Helper()
		got, err := os.ReadFile(leafPromptPath(root))
		if err != nil {
			t.Fatalf("read the body-only leaf prompt: %v", err)
		}
		return got
	}
	assertCopyUnchanged := func(t *testing.T, root string, before []byte) {
		t.Helper()
		if got := copyBytes(t, root); !bytes.Equal(got, before) {
			t.Errorf("BEFORE/AFTER probe — a refused update must leave the body-only leaf prompt as it was; got %d bytes, want %d", len(got), len(before))
		}
	}

	t.Run("a consumer-edited live leaf prompt the plan preserves is the declared seats' prompt, across two updates", func(t *testing.T) {
		root := settled(t)
		rendered := renderedLeaf(t, root)
		first := editLeafSource(t, root, "ADOPTER EDIT ONE: a line the corpus does not carry.\n")
		var out string
		var err error
		stderr := captureStderr(t, func() { out, err = seamUpdateOut(t, root) })
		if err != nil {
			t.Fatalf("update beside a consumer-edited leaf prompt: %v\n%s\n%s", err, out, stderr)
		}
		// The plan preserved the adopter's file — it is what the shipped
		// seats load — and the copy is its body, not the corpus's.
		if got, _ := os.ReadFile(leafSource(root)); !bytes.Equal(got, first) {
			t.Errorf("BEFORE/AFTER probe — update must preserve the consumer-edited leaf prompt; got %d bytes, want %d", len(got), len(first))
		}
		assertCopyIs(t, root, first, "the preserved live leaf prompt")
		if bytes.Equal(resolver.LeafPromptBody(first), resolver.LeafPromptBody(rendered)) {
			t.Fatalf("fixture guard: the edit must change the body")
		}
		assertDeclaredSeatReferencesCopy(t, root)
		if _, recorded := leafPromptLedgerEntry(t, root); !recorded {
			t.Errorf("the harness wrote the body-only leaf prompt: its origin hash must be in the ledger")
		}
		doctorClean(t, root)
		// A later edit flows through on the next update.
		second := editLeafSource(t, root, "ADOPTER EDIT TWO: the line the corpus does not carry, changed.\n")
		if out, err = seamUpdateOut(t, root); err != nil {
			t.Fatalf("second update beside the edit: %v\n%s", err, out)
		}
		assertCopyIs(t, root, second, "the preserved live leaf prompt, after the second edit")
		assertDeclaredSeatReferencesCopy(t, root)
		doctorClean(t, root)
		// The dry-run preview is the live run's promise, and writes nothing.
		withDryRun(t, true)
		dry, dryErr := seamUpdateOut(t, root)
		withDryRun(t, false)
		if dryErr != nil {
			t.Errorf("update --dry-run must preview an update that succeeds; err=%v out:\n%s", dryErr, dry)
		}
		assertCopyIs(t, root, second, "the preserved live leaf prompt (the preview wrote nothing)")
	})

	t.Run("a plan that overwrites derives from the rendered leaf prompt, not from the live bytes", func(t *testing.T) {
		root := settled(t)
		edited := editLeafSource(t, root, "ADOPTER EDIT: not a preserved edit in this row.\n")
		// The ledger records the edited bytes as the harness's own: the plan
		// reads the live file as UNEDITED and overwrites it from staging. The
		// decision follows the plan — not the fact that live differs from
		// staged — so the copy is the rendered body the shipped seat will load.
		fixOriginToLive(t, root, resolver.LeafPromptSourceRelPath)
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("update over a leaf prompt the plan overwrites: %v\n%s", err, out)
		}
		if got, _ := os.ReadFile(leafSource(root)); bytes.Equal(got, edited) {
			t.Errorf("fixture guard: the plan must have overwritten the live leaf prompt from staging")
		}
		assertLeafPromptIsLeafBody(t, root)
		assertDeclaredSeatReferencesCopy(t, root)
	})

	t.Run("an unreadable live leaf prompt under a preserving plan refuses, naming the path", func(t *testing.T) {
		root := settled(t)
		first := editLeafSource(t, root, "ADOPTER EDIT: kept, but not readable in this row.\n")
		realRead := readLiveLeafPrompt
		readLiveLeafPrompt = func(p string) ([]byte, error) {
			if p == leafSource(root) {
				return nil, errors.New("injected read failure (fixture)")
			}
			return realRead(p)
		}
		t.Cleanup(func() { readLiveLeafPrompt = realRead })
		before := copyBytes(t, root)

		var out string
		var err error
		stderr := captureStderr(t, func() { out, err = seamUpdateOut(t, root) })
		if err == nil {
			t.Fatalf("update must refuse when the leaf prompt it preserves cannot be read; out:\n%s\nstderr:\n%s", out, stderr)
		}
		for _, want := range []string{
			resolver.LeafPromptSourceRelPath,
			"cannot be read",
			"`vh-agent-harness accept-platform " + resolver.LeafPromptSourceRelPath + "`",
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal must state %q; got %v", want, err)
			}
		}
		// Nothing was written: the live edit and the copy are as they were.
		if got, _ := os.ReadFile(leafSource(root)); !bytes.Equal(got, first) {
			t.Errorf("a refused update must not touch the live leaf prompt")
		}
		assertCopyUnchanged(t, root, before)
		// The dry-run preview is the refusal the live run gives.
		withDryRun(t, true)
		dry, dryErr := seamUpdateOut(t, root)
		withDryRun(t, false)
		if dryErr == nil || !strings.Contains(dryErr.Error(), resolver.LeafPromptSourceRelPath) {
			t.Errorf("update --dry-run must preview the same refusal; err=%v out:\n%s", dryErr, dry)
		}
		// doctor reports the render failure instead of promising an update.
		if section := doctorSection(seamDoctorOut(t, root), "managed-drift"); !strings.Contains(section, "FAIL") || !strings.Contains(section, resolver.LeafPromptSourceRelPath) {
			t.Errorf("doctor must FAIL managed-drift and name the path; section:\n%s", section)
		}
		// Readable again: the copy follows the live edit.
		readLiveLeafPrompt = realRead
		if out, err = seamUpdateOut(t, root); err != nil {
			t.Fatalf("update once the live leaf prompt is readable again: %v\n%s", err, out)
		}
		assertCopyIs(t, root, first, "the preserved live leaf prompt")
		doctorClean(t, root)
	})

	t.Run("a malformed live leaf prompt the plan preserves refuses, naming the live file", func(t *testing.T) {
		root := settled(t)
		before := copyBytes(t, root)
		if err := os.WriteFile(leafSource(root), []byte("# no frontmatter at all\nBody line.\n"), 0o644); err != nil {
			t.Fatalf("write the malformed live leaf prompt: %v", err)
		}
		var err error
		var out string
		stderr := captureStderr(t, func() { out, err = seamUpdateOut(t, root) })
		if err == nil {
			t.Fatalf("update must refuse a preserved leaf prompt without a closed frontmatter block; out:\n%s\nstderr:\n%s", out, stderr)
		}
		for _, want := range []string{
			"the live leaf prompt " + resolver.LeafPromptSourceRelPath + ", which this update preserves as the adopter's own edit",
			"does not open with a closed YAML frontmatter block at byte zero",
			"`vh-agent-harness accept-platform " + resolver.LeafPromptSourceRelPath + "`",
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal must state %q; got %v", want, err)
			}
		}
		assertCopyUnchanged(t, root, before)
	})

	// The same guard, on the body as OpenCode DELIVERS it: the adopter's edit
	// puts blank lines ahead of a `---` line of its own. The byte-zero guard
	// let that through; OpenCode trims the blank lines off a `{file:}` prompt,
	// so a declared seat would have run on a prompt that opens with `---`.
	// The refusal names the live file, what stood in front of the fence, and
	// the way out; the repair it names makes the copy follow the edit again.
	t.Run("a live leaf prompt whose body opens with a fence behind blank lines refuses, naming the live file", func(t *testing.T) {
		root := settled(t)
		before := copyBytes(t, root)
		malformed := "---\ndescription: edited by the adopter\n---\n\n---\nBody line the adopter added.\n"
		if err := os.WriteFile(leafSource(root), []byte(malformed), 0o644); err != nil {
			t.Fatalf("write the malformed live leaf prompt: %v", err)
		}
		var err error
		var out string
		stderr := captureStderr(t, func() { out, err = seamUpdateOut(t, root) })
		if err == nil {
			t.Fatalf("update must refuse a preserved leaf prompt whose body opens with a fence once the blank lines are trimmed; out:\n%s\nstderr:\n%s", out, stderr)
		}
		for _, want := range []string{
			"the live leaf prompt " + resolver.LeafPromptSourceRelPath + ", which this update preserves as the adopter's own edit",
			"opens with a frontmatter fence of its own (behind 1 blank line break(s), which OpenCode trims off a prompt before it delivers it)",
			"move the fence below a first body line of the live file",
			"`vh-agent-harness accept-platform " + resolver.LeafPromptSourceRelPath + "`",
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal must state %q; got %v", want, err)
			}
		}
		assertCopyUnchanged(t, root, before)
		// The dry-run preview is the refusal the live run gives.
		withDryRun(t, true)
		dry, dryErr := seamUpdateOut(t, root)
		withDryRun(t, false)
		if dryErr == nil || !strings.Contains(dryErr.Error(), "opens with a frontmatter fence of its own") {
			t.Errorf("update --dry-run must preview the same refusal; err=%v out:\n%s", dryErr, dry)
		}
		if section := doctorSection(seamDoctorOut(t, root), "managed-drift"); !strings.Contains(section, "FAIL") || !strings.Contains(section, resolver.LeafPromptSourceRelPath) {
			t.Errorf("doctor must FAIL managed-drift and name the path; section:\n%s", section)
		}
		// Repaired the way the refusal names — the fence below a first body
		// line — the copy follows the live edit again, byte for byte.
		repaired := []byte("---\ndescription: edited by the adopter\n---\n\nBody line the adopter added.\n\n---\nA horizontal rule, below a first body line.\n")
		if err := os.WriteFile(leafSource(root), repaired, 0o644); err != nil {
			t.Fatalf("write the repaired live leaf prompt: %v", err)
		}
		if out, err = seamUpdateOut(t, root); err != nil {
			t.Fatalf("update once the fence is below a first body line: %v\n%s", err, out)
		}
		assertCopyIs(t, root, repaired, "the preserved live leaf prompt, repaired")
		assertDeclaredSeatReferencesCopy(t, root)
		doctorClean(t, root)
	})

	t.Run("a consumer-deleted live leaf prompt refuses, and the way out it names works", func(t *testing.T) {
		root := settled(t)
		rendered := renderedLeaf(t, root)
		before := copyBytes(t, root)
		if err := os.Remove(leafSource(root)); err != nil {
			t.Fatalf("delete the live leaf prompt: %v", err)
		}
		var err error
		var out string
		stderr := captureStderr(t, func() { out, err = seamUpdateOut(t, root) })
		if err == nil {
			t.Fatalf("update must refuse when the leaf prompt it keeps deleted is a declared seat's source; out:\n%s\nstderr:\n%s", out, stderr)
		}
		for _, want := range []string{
			resolver.LeafPromptSourceRelPath,
			"was deleted after the harness rendered it",
			"`vh-agent-harness accept-platform " + resolver.LeafPromptSourceRelPath + "`",
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal must state %q; got %v", want, err)
			}
		}
		assertCopyUnchanged(t, root, before)
		// The way out, as named: remove the declaration, let accept-platform
		// put the rendered leaf prompt back, declare the seat again.
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(resolver.RepoRosterDeclRelPath))); err != nil {
			t.Fatalf("remove the declaration: %v", err)
		}
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("update with no declared seat: %v\n%s", err, out)
		}
		ap, aerr := seamAcceptPlatformOut(t, root, resolver.LeafPromptSourceRelPath)
		if aerr != nil {
			t.Fatalf("accept-platform must restore the deleted leaf prompt — the refusal names it as the way out: %v\n%s", aerr, ap)
		}
		if raw, rerr := os.ReadFile(leafSource(root)); rerr != nil || !bytes.Equal(raw, rendered) {
			t.Fatalf("accept-platform must write the rendered leaf prompt back; err=%v", rerr)
		}
		writeRepoRoster(t, root, oneDeclared)
		if out, err = seamUpdateOut(t, root); err != nil {
			t.Fatalf("update after the declaration is made again: %v\n%s", err, out)
		}
		assertLeafPromptIsLeafBody(t, root)
		assertDeclaredSeatReferencesCopy(t, root)
		doctorClean(t, root)
	})
}

// TestEffectiveRegeneratedPaths_LeafPromptGatedByOriginStore pins the gate
// that makes a foreign file at the leaf prompt path adoptable: the path is
// DECLARED regenerated but EFFECTIVELY so only with an origin entry. Without
// one the shared classifier (planOutcome, doctor, accept-platform) reads a
// live file there as unknown-baseline — never clobbered, and a preserved
// state accept-platform recovers.
func TestEffectiveRegeneratedPaths_LeafPromptGatedByOriginStore(t *testing.T) {
	declared := map[string]bool{resolver.LeafPromptRelPath: true, allowedCommandsRel: true}
	if eff := effectiveRegeneratedPaths(declared, nil); eff[resolver.LeafPromptRelPath] || !eff[allowedCommandsRel] {
		t.Errorf("no store: the leaf prompt must stay migration-protected while allowed-commands.js is always regenerated; got %v", eff)
	}
	if eff := effectiveRegeneratedPaths(declared, originhash.New()); eff[resolver.LeafPromptRelPath] {
		t.Errorf("a store with no entry for the path: the leaf prompt must stay migration-protected; got %v", eff)
	}
	ours := originhash.New()
	ours.OriginHashes[resolver.LeafPromptRelPath] = "sha256:ours"
	if eff := effectiveRegeneratedPaths(declared, ours); !eff[resolver.LeafPromptRelPath] {
		t.Errorf("a ledgered copy is effectively regenerated (a hand edit is overwritten); got %v", eff)
	}
}

// TestSeamOwnershipDefaults pins the ONE assembly of a render's ownership
// map (seamOwnershipDefaults): the generated body-only leaf prompt is
// platform_managed exactly while a seat is declared (so an install with no
// declared seat never classifies, or drift-checks, it), and every path the
// active overlays contributed is an overlay_extension rule — the rule the
// apply classifier is built from, so an override may raise such a path.
func TestSeamOwnershipDefaults(t *testing.T) {
	dormant, err := seamOwnershipDefaults(nil, nil, false)
	if err != nil {
		t.Fatalf("seamOwnershipDefaults (dormant): %v", err)
	}
	if _, ok := dormant[resolver.LeafPromptRelPath]; ok {
		t.Errorf("with no declared seat the generated path must stay out of the map")
	}
	if _, ok := dormant[".opencode/skills/ghost-skill/SKILL.md"]; ok {
		t.Errorf("a path no overlay contributed must not be in the map")
	}

	const overlayFile = ".opencode/skills/ghost-skill/SKILL.md"
	active, err := seamOwnershipDefaults([]string{overlayFile}, nil, true)
	if err != nil {
		t.Fatalf("seamOwnershipDefaults (active): %v", err)
	}
	rule, ok := active[resolver.LeafPromptRelPath]
	if !ok || rule.Class != ownership.ClassPlatformManaged || rule.Provenance != generatedLeafPromptProvenance {
		t.Errorf("a declared seat registers the generated path platform_managed with its provenance; got %+v (ok=%v)", rule, ok)
	}
	if rule, ok := active[overlayFile]; !ok || rule.Class != ownership.ClassOverlayExtension || rule.Provenance != "overlay" {
		t.Errorf("an overlay-contributed path is an overlay_extension rule; got %+v (ok=%v)", rule, ok)
	}
	// The dormant map is untouched by the active one: a fresh map per call.
	if _, ok := dormant[resolver.LeafPromptRelPath]; ok {
		t.Errorf("assembling an active map must not mutate an earlier one")
	}
	// The same map, through the classifier, says the same thing.
	cls, err := seamClassifierWithOverlays(active, nil)
	if err != nil {
		t.Fatalf("seamClassifierWithOverlays: %v", err)
	}
	if c, ok := cls.Classify(overlayFile); !ok || c.Class != ownership.ClassOverlayExtension {
		t.Errorf("the classifier must classify the overlay path from the map; got %+v (ok=%v)", c, ok)
	}
	if _, ok := dormantCls(t).Classify(overlayFile); ok {
		t.Errorf("a classifier over a map without the overlay path must not classify it")
	}
}

// dormantCls is the classifier over the pure core-only map (no overlays,
// nothing staged), the read view a dormant render hands around.
func dormantCls(t *testing.T) *substrate.Classifier {
	t.Helper()
	defaults, err := seamOwnershipDefaults(nil, nil, false)
	if err != nil {
		t.Fatalf("seamOwnershipDefaults: %v", err)
	}
	cls, err := seamClassifierWithOverlays(defaults, nil)
	if err != nil {
		t.Fatalf("seamClassifierWithOverlays: %v", err)
	}
	return cls
}

// TestLiveLeafPromptSource_RequiresThisRendersClassifier pins the structural
// guard of the source selection: it takes the classifier the render hands in
// and builds nothing of its own. No classifier, or one that does not know
// the generated path (so: not built from the map of a render that stages
// it), is refused before anything is read — never a guess at the class.
func TestLiveLeafPromptSource_RequiresThisRendersClassifier(t *testing.T) {
	root := t.TempDir()
	const rel = resolver.LeafPromptSourceRelPath
	for name, cls := range map[string]*substrate.Classifier{"nil": nil, "dormant (does not know the generated path)": dormantCls(t)} {
		if _, err := liveLeafPromptSource(root, []byte("body\n"), cls); err == nil {
			t.Errorf("%s classifier: the source selection must be refused, not guessed; got no error", name)
		} else if !strings.Contains(err.Error(), rel) {
			t.Errorf("%s classifier: the refusal must name the leaf prompt; got %v", name, err)
		}
	}
	// With this render's classifier the source selection answers as before
	// (nothing live: the rendered copy is the source).
	active, err := seamOwnershipDefaults(nil, nil, true)
	if err != nil {
		t.Fatalf("seamOwnershipDefaults (active): %v", err)
	}
	cls, err := seamClassifierWithOverlays(active, nil)
	if err != nil {
		t.Fatalf("seamClassifierWithOverlays: %v", err)
	}
	src, err := liveLeafPromptSource(root, []byte("body\n"), cls)
	if err != nil || src.live || string(src.raw) != "body\n" {
		t.Errorf("this render's classifier: nothing live, so the rendered copy is the source; got %+v (err=%v)", src, err)
	}
}

// --- Retained copy: the dormant life of the generated leaf prompt ----------
//
// ACTIVE = the compiled roster registers at least one declared seat;
// DORMANT = zero declared seats (the capability unselected, the mode
// disabled, or no declared seat in the compiled roster). Nothing in the
// harness removes the live file: a dormant render leaves a copy the harness
// generated exactly as it is, carries its origin-hash entry forward, and
// reads neither the live leaf prompt nor anything else. The tests below
// walk the retention table row by row, in both columns.

// retainedOneDeclared declares ONE active declared seat beside the four
// shipped ones (the five-seat fence leaves room for exactly one).
const retainedOneDeclared = `{ "reviewers": { "commit-reviewer-sec-audit": {} } }` + "\n"

// activeLeafPromptRoot adopts the roster with one declared seat and runs the
// second update the fixture needs before doctor is judged. The body-only
// copy is the rendered leaf body and carries an origin-hash entry.
func activeLeafPromptRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	isolateUserRoster(t)
	writeRepoRoster(t, root, retainedOneDeclared)
	adoptRoster(t, root, "", "")
	if out, err := seamUpdateOut(t, root); err != nil {
		t.Fatalf("second update: %v\n%s", err, out)
	}
	assertLeafPromptIsLeafBody(t, root)
	if _, recorded := leafPromptLedgerEntry(t, root); !recorded {
		t.Fatalf("fixture guard: the copy the harness wrote must carry a ledger entry")
	}
	return root
}

// undeclareLeafPromptSeat removes the repo-level declaration: the next
// render registers no declared seat.
func undeclareLeafPromptSeat(t *testing.T, root string) {
	t.Helper()
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(resolver.RepoRosterDeclRelPath))); err != nil {
		t.Fatalf("remove the declaration: %v", err)
	}
}

// dormantLeafPromptRoutes are the ways a render ends up dormant. The
// predicate is one (declaredSeats() == 0), so retention must hold the same
// for each.
var dormantLeafPromptRoutes = []struct {
	name      string
	goDormant func(t *testing.T, root string)
}{
	{"no declared seat in the compiled roster", undeclareLeafPromptSeat},
	{"the capability unselected", func(t *testing.T, root string) {
		writeProfile(t, root, "profile: supervised\ncapabilities: [core/debate]\n")
	}},
	// `disabled` with the capability still selected is a hard error; the
	// mode turns the compiler off only once the capability is gone too.
	{"the mode disabled", func(t *testing.T, root string) {
		writeProfile(t, root, "profile: supervised\ncapabilities: [core/debate]\nreview_roster:\n  mode: disabled\n")
	}},
}

// quietDormantUpdate runs one live update in a dormant state and pins what
// every dormant row shares: it succeeds and neither stream mentions the
// retained copy.
func quietDormantUpdate(t *testing.T, root string) {
	t.Helper()
	var err error
	var out string
	stderr := captureStderr(t, func() { out, err = seamUpdateOut(t, root) })
	if err != nil {
		t.Fatalf("dormant update: %v\n%s\n%s", err, out, stderr)
	}
	if strings.Contains(out+stderr, resolver.LeafPromptRelPath) {
		t.Errorf("a live dormant update is quiet about the retained copy; out:\n%s\nstderr:\n%s", out, stderr)
	}
}

// dormantDryRun runs `update --dry-run` in a dormant state and returns both
// streams with the update's error.
func dormantDryRun(t *testing.T, root string) (stdout, stderr string, err error) {
	t.Helper()
	withDryRun(t, true)
	stderr = captureStderr(t, func() { stdout, err = seamUpdateOut(t, root) })
	withDryRun(t, false)
	return stdout, stderr, err
}

// seamDiffOut runs `diff` with cwd at root and returns its output and error.
func seamDiffOut(t *testing.T, root string) (string, error) {
	t.Helper()
	var out string
	var err error
	runWithCwd(t, root, func() {
		cmd, buf := newOutCmd()
		err = runDiff(cmd, nil)
		out = buf.String()
	})
	return out, err
}

// leafPromptGuideOut is what `guide` prints for the install at root.
func leafPromptGuideOut(root string) string {
	st := detectHarnessState(root)
	var buf bytes.Buffer
	writeGuide(&buf, st, nextSteps(st))
	return buf.String()
}

// leafPromptCopyBytes reads the live body-only copy, for a BEFORE/AFTER probe.
func leafPromptCopyBytes(t *testing.T, root string) []byte {
	t.Helper()
	got, err := os.ReadFile(leafPromptPath(root))
	if err != nil {
		t.Fatalf("read the body-only leaf prompt: %v", err)
	}
	return got
}

// assertLeafPromptIs pins the live copy against want, byte for byte.
func assertLeafPromptIs(t *testing.T, root string, want []byte, what string) {
	t.Helper()
	if got := leafPromptCopyBytes(t, root); !bytes.Equal(got, want) {
		t.Errorf("the body-only leaf prompt must be %s byte for byte; got %d bytes, want %d", what, len(got), len(want))
	}
}

// assertNoDeclaredSeat pins that no config-block agent references the copy:
// a dormant render registers none.
func assertNoDeclaredSeat(t *testing.T, root string) {
	t.Helper()
	for id, block := range readAgentBlocks(t, root) {
		if strings.Contains(block.Prompt, resolver.LeafPromptRelPath) {
			t.Errorf("no declared seat may reference the body-only copy while dormant; agent %s -> %q", id, block.Prompt)
		}
	}
}

// assertDeclaredSeatReferencesLeafPrompt pins the declared block's {file:}
// reference to the copy.
func assertDeclaredSeatReferencesLeafPrompt(t *testing.T, root string) {
	t.Helper()
	block, ok := readAgentBlocks(t, root)["commit-reviewer-sec-audit"]
	if !ok {
		t.Fatalf("fixture guard: the declared seat must be registered")
	}
	if want := "{file:" + resolver.LeafPromptRelPath + "}"; block.Prompt != want {
		t.Errorf("the declared seat must reference the body-only copy; got %q, want %q", block.Prompt, want)
	}
}

// doctorManagedDriftClean pins a managed-drift section that is in sync and
// does not FAIL.
func doctorManagedDriftClean(t *testing.T, root string) {
	t.Helper()
	if section := doctorSection(seamDoctorOut(t, root), "managed-drift"); !strings.Contains(section, "in sync") || strings.Contains(section, "FAIL") {
		t.Errorf("doctor managed-drift must be in sync; section:\n%s", section)
	}
}

// doctorQuietOnLeafPrompt pins a doctor run that neither FAILs managed
// drift nor mentions the leaf prompt path in the managed-drift or the
// review-roster section.
func doctorQuietOnLeafPrompt(t *testing.T, root string) {
	t.Helper()
	out := seamDoctorOut(t, root)
	if section := doctorSection(out, "managed-drift"); !strings.Contains(section, "in sync") || strings.Contains(section, "FAIL") || strings.Contains(section, resolver.LeafPromptRelPath) {
		t.Errorf("doctor must be clean and quiet about the path; managed-drift section:\n%s", section)
	}
	if section := doctorSection(out, "review-roster"); strings.Contains(section, resolver.LeafPromptRelPath) {
		t.Errorf("doctor's review-roster section must not mention the path; section:\n%s", section)
	}
}

// dropLeafPromptLedgerEntry removes the copy's origin-hash entry and leaves
// the file in place — the no-origin-record state of a dormant path.
func dropLeafPromptLedgerEntry(t *testing.T, root string) {
	t.Helper()
	store, err := originhash.Read(root)
	if err != nil || store == nil {
		t.Fatalf("read the origin-hash store: %v", err)
	}
	delete(store.OriginHashes, resolver.LeafPromptRelPath)
	if err := store.Write(root); err != nil {
		t.Fatalf("rewrite the origin-hash store: %v", err)
	}
	if _, recorded := leafPromptLedgerEntry(t, root); recorded {
		t.Fatalf("fixture guard: the entry must be gone")
	}
}

// editLiveLeafPrompt writes the adopter's edit of the LIVE leaf prompt — a
// marker line ahead of the shipped body, below the frontmatter — and
// returns the edited bytes.
func editLiveLeafPrompt(t *testing.T, root, marker string) []byte {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(resolver.LeafPromptSourceRelPath))
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read the live leaf prompt: %v", err)
	}
	body := resolver.LeafPromptBody(raw)
	edited := append(append([]byte{}, raw[:len(raw)-len(body)]...), []byte(marker)...)
	edited = append(edited, body...)
	if err := os.WriteFile(p, edited, 0o644); err != nil {
		t.Fatalf("write the adopter's edit: %v", err)
	}
	return edited
}

// leafPromptEntryKind is what fileKind calls the entry at the path; the
// test fails when a regular file (or nothing) sits there.
func leafPromptEntryKind(t *testing.T, root string) string {
	t.Helper()
	info, err := os.Lstat(leafPromptPath(root))
	if err != nil {
		t.Fatalf("lstat the path: %v", err)
	}
	if info.Mode().IsRegular() {
		t.Fatalf("fixture guard: a non-regular entry must sit at the path")
	}
	return fileKind(info)
}

// replaceLeafPromptWith removes the copy and plants a non-regular entry at
// its path. The ledger entry is the caller's to keep or drop.
func replaceLeafPromptWith(t *testing.T, root string, plant func(t *testing.T, root string)) {
	t.Helper()
	if err := os.Remove(leafPromptPath(root)); err != nil {
		t.Fatalf("remove the copy: %v", err)
	}
	plant(t, root)
	leafPromptEntryKind(t, root)
}

// leafPromptNonRegularEntries are the non-regular entries the harness must
// refuse while active and leave alone while dormant, each with the kind the
// refusal names.
var leafPromptNonRegularEntries = []struct {
	name  string
	kind  string
	plant func(t *testing.T, root string)
}{
	{"a directory", "a directory", func(t *testing.T, root string) {
		if err := os.Mkdir(leafPromptPath(root), 0o755); err != nil {
			t.Fatalf("mkdir at the path: %v", err)
		}
	}},
	{"a symbolic link", "a symbolic link", func(t *testing.T, root string) {
		target := filepath.Join("..", filepath.FromSlash(strings.TrimPrefix(resolver.LeafPromptSourceRelPath, ".opencode/")))
		if err := os.Symlink(target, leafPromptPath(root)); err != nil {
			t.Fatalf("symlink at the path: %v", err)
		}
	}},
	{"a dangling symbolic link", "a symbolic link", func(t *testing.T, root string) {
		if err := os.Symlink("nowhere.md", leafPromptPath(root)); err != nil {
			t.Fatalf("dangling symlink at the path: %v", err)
		}
	}},
	{"a named pipe", "a named pipe", func(t *testing.T, root string) {
		if runtime.GOOS == "windows" {
			t.Skip("Mkfifo is Unix-only")
		}
		if err := syscall.Mkfifo(leafPromptPath(root), 0o644); err != nil {
			t.Skipf("Mkfifo unsupported on this platform/sandbox (%v); cannot exercise a named pipe", err)
		}
	}},
}

// TestSeamRoster_RetainedLeafPrompt walks the retention table's DORMANT
// column (the ACTIVE column is TestSeamRoster_BodyOnlyLeafPrompt,
// TestSeamRoster_ForeignFileAtLeafPromptPath and
// TestSeamRoster_NonRegularLeafPromptEntry): a copy the harness generated
// is never removed, never refreshed, never scanned, and its origin-hash
// entry is carried forward while the regular file remains.
func TestSeamRoster_RetainedLeafPrompt(t *testing.T) {
	const notice = "seam: notice: " + resolver.LeafPromptRelPath + " is a retained body-only leaf prompt"

	t.Run("a ledgered copy is kept as it is across every dormant route, quiet, ledger byte-identical", func(t *testing.T) {
		for _, route := range dormantLeafPromptRoutes {
			t.Run(route.name, func(t *testing.T) {
				root := activeLeafPromptRoot(t)
				before := leafPromptCopyBytes(t, root)
				ledgerBefore := storeJSON(t, root)
				origin, _ := leafPromptLedgerEntry(t, root)
				route.goDormant(t, root)

				// The preview says it once, and writes nothing.
				stdout, stderr, err := dormantDryRun(t, root)
				if err != nil {
					t.Fatalf("update --dry-run must preview an update that succeeds: %v\n%s\n%s", err, stdout, stderr)
				}
				if n := strings.Count(stderr, notice); n != 1 {
					t.Errorf("update --dry-run must print ONE retention notice; got %d; stderr:\n%s", n, stderr)
				}
				if strings.Count(stdout+stderr, resolver.LeafPromptRelPath) != 1 {
					t.Errorf("the preview must mention the path exactly once; stdout:\n%s\nstderr:\n%s", stdout, stderr)
				}
				assertLeafPromptIs(t, root, before, "the copy (the preview wrote nothing)")
				if got := storeJSON(t, root); got != ledgerBefore {
					t.Errorf("the preview must not write the ledger; before:\n%s\nafter:\n%s", ledgerBefore, got)
				}

				// The live run is quiet and keeps everything, repeatedly. The
				// ledger must be byte-identical across REPEATED dormant
				// updates once the render has settled: the undeclaration
				// itself legitimately rewrites the entries of the paths it
				// changes (opencode.jsonc, the artifact — a deselection of
				// the compiler settles in two steps), never the leaf entry,
				// which is carried forward through every one of them.
				settled := ""
				for i := 1; i <= 3; i++ {
					quietDormantUpdate(t, root)
					assertLeafPromptIs(t, root, before, "the retained copy")
					if got, ok := leafPromptLedgerEntry(t, root); !ok || got != origin {
						t.Errorf("dormant update %d: the origin entry must be carried forward; got %q (ok=%v), want %q", i, got, ok, origin)
					}
					if cur := storeJSON(t, root); cur == settled {
						break
					} else {
						settled = cur
					}
				}
				if got := storeJSON(t, root); got != settled {
					t.Errorf("origin-hashes.json must be byte-identical across repeated dormant updates (three in a row still differed); settled:\n%s\nafter:\n%s", settled, got)
				}
				assertNoDeclaredSeat(t, root)

				// Residue: diff is quiet on it. (The adoptRoster fixture strips
				// the FULL recipe down to the roster capability, so diff
				// reports that deselection's release residue here — a fixture
				// artifact, not this path's; the residue-free fixture is
				// TestSeamRoster_RetainedLeafPromptResidueIsQuietButASiblingStrayIsNot.)
				if out, err := seamDiffOut(t, root); strings.Contains(out, resolver.LeafPromptRelPath) {
					t.Errorf("diff must report nothing about the retained copy; err=%v out:\n%s", err, out)
				}
			})
		}
	})

	t.Run("a ledgered copy that differs from the leaf body is kept as it is: no refresh", func(t *testing.T) {
		root := activeLeafPromptRoot(t)
		undeclareLeafPromptSeat(t, root)
		const sentinel = "edited by hand while no seat was declared\n"
		if err := os.WriteFile(leafPromptPath(root), []byte(sentinel), 0o644); err != nil {
			t.Fatalf("plant the sentinel: %v", err)
		}
		origin, _ := leafPromptLedgerEntry(t, root)
		if _, stderr, err := dormantDryRun(t, root); err != nil || !strings.Contains(stderr, notice) {
			t.Errorf("the preview must still print the retention notice; err=%v stderr:\n%s", err, stderr)
		}
		quietDormantUpdate(t, root)
		assertLeafPromptIs(t, root, []byte(sentinel), "a ledgered copy that differs (kept as it is)")
		if got, ok := leafPromptLedgerEntry(t, root); !ok || got != origin {
			t.Errorf("the origin entry must be carried forward untouched; got %q (ok=%v), want %q", got, ok, origin)
		}
		doctorManagedDriftClean(t, root)
		if out := leafPromptGuideOut(root); strings.Count(out, "leaf-prompt: ") != 1 {
			t.Errorf("guide must show the one State line; out:\n%s", out)
		}
	})

	t.Run("a copy with no origin record is left alone: silent, nothing fabricated, --all excludes it", func(t *testing.T) {
		root := activeLeafPromptRoot(t)
		undeclareLeafPromptSeat(t, root)
		dropLeafPromptLedgerEntry(t, root)
		before := leafPromptCopyBytes(t, root)
		if stdout, stderr, err := dormantDryRun(t, root); err != nil || strings.Contains(stdout+stderr, resolver.LeafPromptRelPath) {
			t.Errorf("a copy without an origin record is not the render's business; err=%v stdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		}
		quietDormantUpdate(t, root)
		assertLeafPromptIs(t, root, before, "a copy without an origin record")
		if _, recorded := leafPromptLedgerEntry(t, root); recorded {
			t.Errorf("no origin entry may be fabricated for a file the ledger does not carry")
		}
		doctorQuietOnLeafPrompt(t, root)
		if out, _ := seamDiffOut(t, root); strings.Contains(out, resolver.LeafPromptRelPath) {
			t.Errorf("diff must be quiet on the path; out:\n%s", out)
		}
		// accept-platform --all does not candidate it, in the preview or live.
		if dry := seamAcceptPlatformBatchDryRun(t, root, true, false); strings.Contains(dry, resolver.LeafPromptRelPath) {
			t.Errorf("--all must not candidate a dormant path without an origin record; dry-run:\n%s", dry)
		}
		ap, aerr := seamAcceptPlatformBatchOut(t, root, true, false)
		if aerr != nil {
			t.Fatalf("accept-platform --all: %v\n%s", aerr, ap)
		}
		if strings.Contains(ap, resolver.LeafPromptRelPath) {
			t.Errorf("--all must leave the path out of its report; out:\n%s", ap)
		}
		assertLeafPromptIs(t, root, before, "a copy without an origin record (after --all)")
		if _, recorded := leafPromptLedgerEntry(t, root); recorded {
			t.Errorf("--all must not adopt a dormant path without an origin record")
		}
	})

	t.Run("a non-regular entry is left alone and silent", func(t *testing.T) {
		for _, entry := range leafPromptNonRegularEntries {
			for _, withEntry := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s (%s)", entry.name, map[bool]string{true: "with a ledger entry", false: "without a ledger entry"}[withEntry]), func(t *testing.T) {
					root := activeLeafPromptRoot(t)
					undeclareLeafPromptSeat(t, root)
					replaceLeafPromptWith(t, root, entry.plant)
					if !withEntry {
						dropLeafPromptLedgerEntry(t, root)
					}
					if stdout, stderr, err := dormantDryRun(t, root); err != nil || strings.Contains(stdout+stderr, resolver.LeafPromptRelPath) {
						t.Errorf("a non-regular entry is not the render's business while dormant; err=%v stdout:\n%s\nstderr:\n%s", err, stdout, stderr)
					}
					quietDormantUpdate(t, root)
					if got := leafPromptEntryKind(t, root); got != entry.kind {
						t.Errorf("the entry must be left as it was; got %q, want %q", got, entry.kind)
					}
					if _, recorded := leafPromptLedgerEntry(t, root); recorded {
						t.Errorf("nothing may claim authorship of a non-regular entry (a stale entry is dropped, none is carried)")
					}
					doctorQuietOnLeafPrompt(t, root)
					if out, _ := seamDiffOut(t, root); strings.Contains(out, resolver.LeafPromptRelPath) {
						t.Errorf("diff must be quiet on the path; out:\n%s", out)
					}
				})
			}
		}
	})

	t.Run("removed by hand: the ledger entry is dropped cleanly and nothing is said", func(t *testing.T) {
		root := activeLeafPromptRoot(t)
		undeclareLeafPromptSeat(t, root)
		if err := os.Remove(leafPromptPath(root)); err != nil {
			t.Fatalf("remove the copy by hand: %v", err)
		}
		if stdout, stderr, err := dormantDryRun(t, root); err != nil || strings.Contains(stdout+stderr, resolver.LeafPromptRelPath) {
			t.Errorf("nothing to retain, nothing to say; err=%v stdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		}
		quietDormantUpdate(t, root)
		if _, serr := os.Lstat(leafPromptPath(root)); !os.IsNotExist(serr) {
			t.Errorf("a removed copy must not be re-created while dormant: %v", serr)
		}
		if _, recorded := leafPromptLedgerEntry(t, root); recorded {
			t.Errorf("the stale origin entry must be dropped once the file is gone")
		}
		doctorManagedDriftClean(t, root)
		if out := leafPromptGuideOut(root); strings.Contains(out, "leaf-prompt:") {
			t.Errorf("guide must say nothing of a copy that is gone; out:\n%s", out)
		}
		if out, _ := seamDiffOut(t, root); strings.Contains(out, resolver.LeafPromptRelPath) {
			t.Errorf("diff must say nothing of a copy that is gone; out:\n%s", out)
		}
		// Declaring a seat again seeds the copy as a first declaration does.
		writeRepoRoster(t, root, retainedOneDeclared)
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("update after the declaration is made again: %v\n%s", err, out)
		}
		assertLeafPromptIsLeafBody(t, root)
		assertDeclaredSeatReferencesLeafPrompt(t, root)
		if _, recorded := leafPromptLedgerEntry(t, root); !recorded {
			t.Errorf("the re-seeded copy must carry a ledger entry again")
		}
	})

	t.Run("doctor stays PASS and its review-roster section says it once", func(t *testing.T) {
		root := activeLeafPromptRoot(t)
		undeclareLeafPromptSeat(t, root)
		quietDormantUpdate(t, root)
		out := seamDoctorOut(t, root)
		doctorManagedDriftClean(t, root)
		section := doctorSection(out, "review-roster")
		if section == "" {
			t.Fatalf("fixture guard: the section is shown beside a compiled artifact on disk")
		}
		if !strings.Contains(section, "PASS") || strings.Contains(section, "FAIL") || strings.Contains(section, "WARN") {
			t.Errorf("a retained copy is a state, not drift: the section must PASS; section:\n%s", section)
		}
		if n := strings.Count(section, "retained: "+resolver.LeafPromptRelPath); n != 1 {
			t.Errorf("the section must carry ONE retained-copy info line; got %d; section:\n%s", n, section)
		}
		// Control: the same install while active shows no such line.
		active := activeLeafPromptRoot(t)
		if section := doctorSection(seamDoctorOut(t, active), "review-roster"); strings.Contains(section, "retained: ") {
			t.Errorf("an active copy is not retained; section:\n%s", section)
		}
	})

	t.Run("guide shows one State line only while the copy is retained", func(t *testing.T) {
		root := activeLeafPromptRoot(t)
		if out := leafPromptGuideOut(root); strings.Contains(out, "leaf-prompt:") {
			t.Errorf("an active copy is not retained; guide must not say so; out:\n%s", out)
		}
		undeclareLeafPromptSeat(t, root)
		// The APPLIED artifact still declares the seat until the next update.
		if out := leafPromptGuideOut(root); strings.Contains(out, "leaf-prompt:") {
			t.Errorf("guide reads the applied artifact, which still declares a seat; out:\n%s", out)
		}
		quietDormantUpdate(t, root)
		out := leafPromptGuideOut(root)
		if n := strings.Count(out, "leaf-prompt: "); n != 1 {
			t.Errorf("guide must show exactly one State line; got %d; out:\n%s", n, out)
		}
		for _, want := range []string{resolver.LeafPromptRelPath + " retained", "never removed automatically", "re-declaring a seat refreshes it"} {
			if !strings.Contains(out, want) {
				t.Errorf("the State line must state %q; out:\n%s", want, out)
			}
		}
	})

	t.Run("a never-opted-in install leaves the ledger untouched", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		seamInstallInto(t, root)
		before := storeJSON(t, root)
		quietDormantUpdate(t, root)
		if after := storeJSON(t, root); after != before {
			t.Errorf("origin-hashes.json must be untouched on a never-opted-in install; before:\n%s\nafter:\n%s", before, after)
		}
		if _, recorded := leafPromptLedgerEntry(t, root); recorded {
			t.Errorf("no entry may be recorded for a file the harness never wrote")
		}
		if _, serr := os.Lstat(leafPromptPath(root)); !os.IsNotExist(serr) {
			t.Errorf("a never-opted-in install must not write the copy: %v", serr)
		}
	})
}

// TestSeamRoster_ReAdoptionRefreshesRetainedLeafPrompt pins the closed
// policy point: dormant means kept as it is, and ACTIVE means re-derived on
// every update — so declaring a seat again refreshes the retained copy
// without a false foreign-file refusal, which is exactly what the carried
// origin entry buys.
func TestSeamRoster_ReAdoptionRefreshesRetainedLeafPrompt(t *testing.T) {
	t.Run("a copy edited while dormant is refreshed from the live leaf prompt", func(t *testing.T) {
		root := activeLeafPromptRoot(t)
		undeclareLeafPromptSeat(t, root)
		quietDormantUpdate(t, root)
		if err := os.WriteFile(leafPromptPath(root), []byte("edited while dormant\n"), 0o644); err != nil {
			t.Fatalf("plant the dormant edit: %v", err)
		}
		if _, recorded := leafPromptLedgerEntry(t, root); !recorded {
			t.Fatalf("fixture guard: the entry must have been carried through the dormant update")
		}
		writeRepoRoster(t, root, retainedOneDeclared)
		var err error
		var out string
		stderr := captureStderr(t, func() { out, err = seamUpdateOut(t, root) })
		if err != nil {
			t.Fatalf("re-declaring a seat must refresh the retained copy, never refuse it as foreign: %v\n%s\n%s", err, out, stderr)
		}
		assertLeafPromptIsLeafBody(t, root)
		assertDeclaredSeatReferencesLeafPrompt(t, root)
		doctorManagedDriftClean(t, root)
		if out := leafPromptGuideOut(root); strings.Contains(out, "leaf-prompt:") {
			t.Errorf("the copy is active again; guide must not say retained; out:\n%s", out)
		}
	})

	t.Run("an edit of the live leaf prompt made while dormant flows into the copy on re-adoption", func(t *testing.T) {
		root := activeLeafPromptRoot(t)
		undeclareLeafPromptSeat(t, root)
		quietDormantUpdate(t, root)
		retained := leafPromptCopyBytes(t, root)
		edited := editLiveLeafPrompt(t, root, "ADOPTER EDIT MADE WHILE DORMANT: the corpus does not carry this line.\n")
		if bytes.Equal(resolver.LeafPromptBody(edited), retained) {
			t.Fatalf("fixture guard: the edit must change the body")
		}
		quietDormantUpdate(t, root)
		assertLeafPromptIs(t, root, retained, "the retained copy beside a live edit (no refresh while dormant)")
		writeRepoRoster(t, root, retainedOneDeclared)
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("update on re-adoption: %v\n%s", err, out)
		}
		assertLeafPromptIs(t, root, resolver.LeafPromptBody(edited), "the live leaf prompt, on re-adoption")
		assertDeclaredSeatReferencesLeafPrompt(t, root)
	})
}

// TestSeamRoster_RetainedLeafPromptIsIndependentOfTheLiveSource pins the
// source row of the dormant column: the live leaf prompt is never read
// while dormant, so an edit, a malformation, or a deletion of it changes
// nothing for the retained copy — and none of them is a refusal either.
func TestSeamRoster_RetainedLeafPromptIsIndependentOfTheLiveSource(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(t *testing.T, root string)
	}{
		{"edited", func(t *testing.T, root string) {
			editLiveLeafPrompt(t, root, "ADOPTER EDIT: made while dormant.\n")
		}},
		{"malformed", func(t *testing.T, root string) {
			if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(resolver.LeafPromptSourceRelPath)), []byte("no frontmatter fence at all\n"), 0o644); err != nil {
				t.Fatalf("malform the live leaf prompt: %v", err)
			}
		}},
		{"deleted", func(t *testing.T, root string) {
			if err := os.Remove(filepath.Join(root, filepath.FromSlash(resolver.LeafPromptSourceRelPath))); err != nil {
				t.Fatalf("delete the live leaf prompt: %v", err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := activeLeafPromptRoot(t)
			undeclareLeafPromptSeat(t, root)
			retained := leafPromptCopyBytes(t, root)
			origin, _ := leafPromptLedgerEntry(t, root)
			tc.mutate(t, root)
			quietDormantUpdate(t, root)
			assertLeafPromptIs(t, root, retained, "the retained copy (the live source is not read while dormant)")
			if got, ok := leafPromptLedgerEntry(t, root); !ok || got != origin {
				t.Errorf("the origin entry must be carried forward; got %q (ok=%v), want %q", got, ok, origin)
			}
		})
	}
}

// TestSeamRoster_NonRegularLeafPromptEntry pins the last row of the ACTIVE
// column: an entry at the path that is not a regular file is refused
// before the ledger is consulted and before any write — whatever the
// ledger says — naming the path, the kind of entry, and the ONE truthful
// remedy (removal by hand: `accept-platform` has no bytes to adopt into a
// directory). doctor's managed-drift FAILs under its one rule for every
// managed path (path, kind, the same remedy; never a promise of an update).
func TestSeamRoster_NonRegularLeafPromptEntry(t *testing.T) {
	for _, entry := range leafPromptNonRegularEntries {
		for _, withEntry := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s (%s)", entry.name, map[bool]string{true: "with a ledger entry", false: "without a ledger entry"}[withEntry]), func(t *testing.T) {
				root := activeLeafPromptRoot(t)
				replaceLeafPromptWith(t, root, entry.plant)
				if !withEntry {
					dropLeafPromptLedgerEntry(t, root)
				}
				ledgerBefore := storeJSON(t, root)
				// The declared seat is already registered in this fixture: a
				// refused update must leave its registration exactly as it was.
				cfgBefore, err := os.ReadFile(filepath.Join(root, "opencode.jsonc"))
				if err != nil {
					t.Fatalf("read opencode.jsonc: %v", err)
				}
				refusal := "is " + entry.kind + ", not a regular file"

				var out string
				stderr := captureStderr(t, func() { out, err = seamUpdateOut(t, root) })
				if err == nil {
					t.Fatalf("update must refuse a non-regular entry while a seat is declared; out:\n%s\nstderr:\n%s", out, stderr)
				}
				for _, want := range []string{resolver.LeafPromptRelPath, refusal, "Remove it by hand", "re-run `vh-agent-harness update`"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("the refusal must state %q; got %v", want, err)
					}
				}
				if strings.Contains(err.Error(), "accept-platform") {
					t.Errorf("a non-regular entry has ONE remedy, removal by hand; got %v", err)
				}
				// Zero writes: the entry, the ledger and the config are as they were.
				if got := leafPromptEntryKind(t, root); got != entry.kind {
					t.Errorf("a refused update must leave the entry as it was; got %q, want %q", got, entry.kind)
				}
				if got := storeJSON(t, root); got != ledgerBefore {
					t.Errorf("a refused update must not write the ledger; before:\n%s\nafter:\n%s", ledgerBefore, got)
				}
				if got, rerr := os.ReadFile(filepath.Join(root, "opencode.jsonc")); rerr != nil || !bytes.Equal(got, cfgBefore) {
					t.Errorf("a refused update must not touch opencode.jsonc; err=%v", rerr)
				}

				// The preview is the refusal the live run gives.
				withDryRun(t, true)
				_, dryErr := seamUpdateOut(t, root)
				withDryRun(t, false)
				if dryErr == nil || !strings.Contains(dryErr.Error(), refusal) {
					t.Errorf("update --dry-run must preview the same refusal; err=%v", dryErr)
				}

				// doctor reports the same condition instead of promising an
				// update — under its one managed-drift rule for every managed
				// path, so the clause is the section's own line for the path
				// (bounded: a regression is a failed timeout, not a hung run).
				var section string
				bounded(t, "doctor over "+entry.name+" at the generated prompt path", func() {
					section = doctorSection(seamDoctorOut(t, root), "managed-drift")
				})
				if !strings.Contains(section, "FAIL") {
					t.Errorf("doctor must FAIL managed-drift; section:\n%s", section)
				}
				assertNonRegularClause(t, section, resolver.LeafPromptRelPath, entry.kind)
				if got := storeJSON(t, root); got != ledgerBefore {
					t.Errorf("doctor writes nothing; before:\n%s\nafter:\n%s", ledgerBefore, got)
				}

				// The remedy, as named: remove it by hand, then update.
				if err := os.Remove(leafPromptPath(root)); err != nil {
					t.Fatalf("remove by hand: %v", err)
				}
				if out, err = seamUpdateOut(t, root); err != nil {
					t.Fatalf("update after the removal: %v\n%s", err, out)
				}
				assertLeafPromptIsLeafBody(t, root)
				assertDeclaredSeatReferencesLeafPrompt(t, root)
			})
		}
	}
}

// TestSeamRoster_NamedPipeAtLeafPromptPath_DoctorAndDiffReturnPromptly pins
// that doctor's managed-drift loop and `diff` never OPEN the entry at the
// generated prompt path. Both used to read every managed live path — doctor's
// loop and `diff` through os.ReadFile — so a named pipe there blocked them
// until a writer appeared; a leaf-prompt-only pre-pass kept doctor from
// reaching that open for this one path, and `diff` had nothing. The
// inspect-first reader (readLiveEntry) now covers every managed path, the
// pre-pass keeps only the foreign-FILE case, and both commands report the
// entry by path and kind — under bounded(), so a regression is a failed
// timeout, not a hung run.
func TestSeamRoster_NamedPipeAtLeafPromptPath_DoctorAndDiffReturnPromptly(t *testing.T) {
	root := activeLeafPromptRoot(t)
	// Control: the harness's own regular copy is in sync and diff reports
	// nothing about the path (the full-recipe fixture has standing
	// unexpected files of its own, so only the path's absence is asserted).
	doctorManagedDriftClean(t, root)
	if out, err := seamDiffOut(t, root); strings.Contains(out, resolver.LeafPromptRelPath) || strings.Contains(out, "non-regular") {
		t.Fatalf("control: a regular copy is unreported by diff; err=%v out:\n%s", err, out)
	}
	replaceLeafPromptWith(t, root, func(t *testing.T, root string) { mkfifo(t, leafPromptPath(root)) })
	ledgerBefore := storeJSON(t, root)

	// doctor returns promptly; managed-drift FAILs naming the path, the kind
	// and the one remedy, and the whole run is UNHEALTHY.
	var out string
	bounded(t, "doctor over a named pipe at the generated prompt path", func() { out = seamDoctorOut(t, root) })
	section := doctorSection(out, "managed-drift")
	if !strings.Contains(section, "FAIL") {
		t.Errorf("doctor must FAIL managed-drift; section:\n%s", section)
	}
	assertNonRegularClause(t, section, resolver.LeafPromptRelPath, "a named pipe")
	if !strings.Contains(out, "result: UNHEALTHY") {
		t.Errorf("a non-regular entry at the generated prompt path makes doctor UNHEALTHY; out:\n%s", out)
	}

	// diff returns promptly, reports the entry as non-regular-entry (never
	// as drifted or missing), and exits non-zero.
	var dout string
	var derr error
	bounded(t, "diff over a named pipe at the generated prompt path", func() { dout, derr = seamDiffOut(t, root) })
	if derr == nil {
		t.Errorf("diff must exit non-zero on a non-regular entry; out:\n%s", dout)
	}
	line := diffLineFor(dout, resolver.LeafPromptRelPath)
	for _, want := range []string{"non-regular-entry", "a named pipe"} {
		if !strings.Contains(line, want) {
			t.Errorf("diff's line for the path must state %q; line:%q out:\n%s", want, line, dout)
		}
	}
	for _, notWant := range []string{"drifted-vs-render", "missing", "unexpected"} {
		if strings.Contains(line, notWant) {
			t.Errorf("a non-regular entry is read as none of the other categories; found %q; line:%q", notWant, line)
		}
	}
	if !strings.Contains(dout, "1 non-regular-entry") {
		t.Errorf("diff's summary must count the non-regular entry; out:\n%s", dout)
	}

	// Nothing was written: the entry is still the pipe, no temporary file was
	// left beside it, and the ledger is byte-identical.
	if got := leafPromptEntryKind(t, root); got != "a named pipe" {
		t.Errorf("the named pipe must be left as planted; got %q", got)
	}
	assertNoTempBeside(t, filepath.Dir(leafPromptPath(root)))
	if got := storeJSON(t, root); got != ledgerBefore {
		t.Errorf("neither command writes the ledger; before:\n%s\nafter:\n%s", ledgerBefore, got)
	}
}

// TestSeamRoster_RetainedLeafPromptResidueIsQuietButASiblingStrayIsNot pins
// the residue classification: no new class — the retained copy's EXACT
// path is exempt (inactive) while dormant, and nothing wider is. The
// fixture keeps the FULL recipe and adds only the roster capability, so
// diff has no deselection residue of its own to report.
func TestSeamRoster_RetainedLeafPromptResidueIsQuietButASiblingStrayIsNot(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	seamInstallInto(t, root)
	raw, err := os.ReadFile(filepath.Join(root, harnessProfileName))
	if err != nil {
		t.Fatalf("read the installed profile: %v", err)
	}
	if !strings.Contains(string(raw), "capabilities:\n") {
		t.Fatalf("fixture guard: the frozen recipe must carry a capabilities list")
	}
	writeProfile(t, root, strings.Replace(string(raw), "capabilities:\n", "capabilities:\n  - core/review-roster\n", 1))
	writeRepoRoster(t, root, retainedOneDeclared)
	for i := 0; i < 2; i++ {
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("update %d on the full recipe: %v\n%s", i+1, err, out)
		}
	}
	assertLeafPromptIsLeafBody(t, root)
	undeclareLeafPromptSeat(t, root)
	quietDormantUpdate(t, root)
	if out, err := seamDiffOut(t, root); err != nil || strings.Contains(out, resolver.LeafPromptRelPath) || !strings.Contains(out, "0 drifted-vs-render, 0 missing, 0 unexpected") {
		t.Errorf("diff must report nothing unexpected beside the retained copy; err=%v out:\n%s", err, out)
	}
	stray := filepath.Join(root, ".opencode", "config", "stray.md")
	if err := os.MkdirAll(filepath.Dir(stray), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(stray, []byte("stray\n"), 0o644); err != nil {
		t.Fatalf("write the sibling stray file: %v", err)
	}
	out, err := seamDiffOut(t, root)
	if err == nil || !strings.Contains(out, "unexpected") || !strings.Contains(out, ".opencode/config/stray.md") {
		t.Errorf("a sibling stray file must still be reported unexpected; err=%v out:\n%s", err, out)
	}
	if strings.Contains(out, resolver.LeafPromptRelPath) {
		t.Errorf("the retained copy itself must stay exempt; out:\n%s", out)
	}
}

// TestDormantLeafPromptOrigin pins what reads as a retained copy: a REGULAR
// file at the path that the ledger carries — and nothing else.
func TestDormantLeafPromptOrigin(t *testing.T) {
	const origin = "sha256:retained"
	writeCopy := func(t *testing.T, root string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(leafPromptPath(root)), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(leafPromptPath(root), []byte("body\n"), 0o644); err != nil {
			t.Fatalf("write the copy: %v", err)
		}
	}
	ledger := func(t *testing.T, root string) {
		t.Helper()
		store := originhash.New()
		store.OriginHashes[resolver.LeafPromptRelPath] = origin
		if err := store.Write(root); err != nil {
			t.Fatalf("write the ledger: %v", err)
		}
	}

	if _, ok := dormantLeafPromptOrigin(t.TempDir()); ok {
		t.Errorf("nothing at the path: nothing to carry")
	}
	bare := t.TempDir()
	writeCopy(t, bare)
	if _, ok := dormantLeafPromptOrigin(bare); ok {
		t.Errorf("a regular file without a ledger entry is foreign or unknown-baseline: not a retained copy")
	}
	stale := t.TempDir()
	ledger(t, stale)
	if _, ok := dormantLeafPromptOrigin(stale); ok {
		t.Errorf("a ledger entry beside an absent file is stale: nothing to carry")
	}
	kept := t.TempDir()
	writeCopy(t, kept)
	ledger(t, kept)
	if got, ok := dormantLeafPromptOrigin(kept); !ok || got != origin {
		t.Errorf("a ledgered regular file is a retained copy; got %q (ok=%v), want %q", got, ok, origin)
	}
	for name, plant := range map[string]func(t *testing.T, root string){
		"a directory": func(t *testing.T, root string) {
			if err := os.Mkdir(leafPromptPath(root), 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"a symbolic link": func(t *testing.T, root string) {
			if err := os.Symlink("elsewhere.md", leafPromptPath(root)); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Dir(leafPromptPath(root)), 0o755); err != nil {
				t.Fatal(err)
			}
			plant(t, root)
			ledger(t, root)
			if _, ok := dormantLeafPromptOrigin(root); ok {
				t.Errorf("a non-regular entry is never a retained copy, whatever the ledger says")
			}
		})
	}
	corrupt := t.TempDir()
	writeCopy(t, corrupt)
	if err := os.MkdirAll(filepath.Join(corrupt, ".vh-agent-harness"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(corrupt, ".vh-agent-harness", originhash.FileName), []byte("{not json"), 0o644); err != nil {
		t.Fatalf("write the corrupt ledger: %v", err)
	}
	if _, err := originhash.Read(corrupt); err == nil {
		t.Fatalf("fixture guard: the ledger must be unreadable")
	}
	if _, ok := dormantLeafPromptOrigin(corrupt); ok {
		t.Errorf("a ledger that cannot be read proves nothing: no copy is claimed")
	}
}

// TestPreserveDormantLeafPromptOrigin pins the one writer of the ledger
// beside substrate.Apply: the entry is put back after the apply that
// dropped it, and only then.
func TestPreserveDormantLeafPromptOrigin(t *testing.T) {
	const origin = "sha256:retained"
	writeCopy := func(t *testing.T, root string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(leafPromptPath(root)), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(leafPromptPath(root), []byte("body\n"), 0o644); err != nil {
			t.Fatalf("write the copy: %v", err)
		}
	}
	readStore := func(t *testing.T, root string) *originhash.Store {
		t.Helper()
		store, err := originhash.Read(root)
		if err != nil {
			t.Fatalf("read the ledger: %v", err)
		}
		return store
	}

	t.Run("a dropped entry is put back, and only it", func(t *testing.T) {
		root := t.TempDir()
		writeCopy(t, root)
		full := originhash.New()
		full.OriginHashes[resolver.LeafPromptRelPath] = origin
		full.OriginHashes[".opencode/agents/build.md"] = "sha256:other"
		if err := full.Write(root); err != nil {
			t.Fatalf("write the ledger: %v", err)
		}
		want := storeJSON(t, root)
		// What Apply leaves behind for a dormant generation: the entry of
		// the unstaged path is gone, every other entry intact.
		dropped := originhash.New()
		dropped.OriginHashes[".opencode/agents/build.md"] = "sha256:other"
		if err := dropped.Write(root); err != nil {
			t.Fatalf("write the dropped ledger: %v", err)
		}
		if got := storeJSON(t, root); got == want {
			t.Fatalf("fixture guard: the dropped ledger must differ")
		}
		if err := preserveDormantLeafPromptOrigin(root, origin); err != nil {
			t.Fatalf("preserve: %v", err)
		}
		if got := storeJSON(t, root); got != want {
			t.Errorf("the entry must be put back exactly as it was; got:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("an entry that already reads origin is left alone", func(t *testing.T) {
		root := t.TempDir()
		writeCopy(t, root)
		store := originhash.New()
		store.OriginHashes[resolver.LeafPromptRelPath] = origin
		if err := store.Write(root); err != nil {
			t.Fatalf("write the ledger: %v", err)
		}
		ledger := filepath.Join(root, ".vh-agent-harness", "origin-hashes.json")
		old := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
		if err := os.Chtimes(ledger, old, old); err != nil {
			t.Fatalf("set the ledger mtime: %v", err)
		}
		if err := preserveDormantLeafPromptOrigin(root, origin); err != nil {
			t.Fatalf("preserve: %v", err)
		}
		if info, err := os.Stat(ledger); err != nil || !info.ModTime().Equal(old) {
			t.Errorf("an unchanged entry must not be rewritten (the ledger stays byte- and mtime-identical); err=%v mtime=%v", err, info)
		}
	})

	t.Run("no regular file, nothing carried", func(t *testing.T) {
		for name, arrange := range map[string]func(t *testing.T, root string){
			"the file was removed in the meantime": func(t *testing.T, root string) {
				writeCopy(t, root)
				if err := os.Remove(leafPromptPath(root)); err != nil {
					t.Fatal(err)
				}
			},
			"a non-regular entry replaced it": func(t *testing.T, root string) {
				if err := os.MkdirAll(leafPromptPath(root), 0o755); err != nil {
					t.Fatal(err)
				}
			},
		} {
			t.Run(name, func(t *testing.T) {
				root := t.TempDir()
				arrange(t, root)
				before := storeJSON(t, root)
				if err := preserveDormantLeafPromptOrigin(root, origin); err != nil {
					t.Fatalf("preserve: %v", err)
				}
				if after := storeJSON(t, root); after != before {
					t.Errorf("nothing to carry, nothing written; before:\n%s\nafter:\n%s", before, after)
				}
				if _, recorded := leafPromptLedgerEntry(t, root); recorded {
					t.Errorf("no entry may be written for a file that is not there")
				}
			})
		}
	})

	t.Run("no ledger yet: created with the single entry", func(t *testing.T) {
		root := t.TempDir()
		writeCopy(t, root)
		if err := preserveDormantLeafPromptOrigin(root, origin); err != nil {
			t.Fatalf("preserve: %v", err)
		}
		store := readStore(t, root)
		if got, recorded := store.Lookup(resolver.LeafPromptRelPath); !recorded || got != origin || len(store.OriginHashes) != 1 {
			t.Errorf("the ledger must be created carrying exactly the retained entry; got %+v", store.OriginHashes)
		}
	})
}

// TestRetainedLeafPromptLine pins the diagnostics predicate: the line is
// said only for a settled dormant render beside a retained copy.
func TestRetainedLeafPromptLine(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(leafPromptPath(root)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(leafPromptPath(root), []byte("body\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := originhash.New()
	store.OriginHashes[resolver.LeafPromptRelPath] = "sha256:retained"
	if err := store.Write(root); err != nil {
		t.Fatal(err)
	}
	active := &rosterCompile{roster: &resolver.CompiledRoster{Seats: []resolver.Seat{{Declared: true}}}}
	if got := retainedLeafPromptLine(root, active, false); got != "" {
		t.Errorf("a render that registers a seat leaves no retained copy to report; got %q", got)
	}
	if got := retainedLeafPromptLine(root, nil, true); got != "" {
		t.Errorf("a render that failed says nothing about the seats; got %q", got)
	}
	if got := retainedLeafPromptLine(root, nil, false); !strings.Contains(got, "retained: "+resolver.LeafPromptRelPath) || !strings.Contains(got, "never removed automatically") {
		t.Errorf("a dormant render beside a ledgered copy reports it once; got %q", got)
	}
	if err := os.Remove(leafPromptPath(root)); err != nil {
		t.Fatal(err)
	}
	if got := retainedLeafPromptLine(root, nil, false); got != "" {
		t.Errorf("no file, nothing to report; got %q", got)
	}
}

// TestGuideRetainedLeafPromptState pins the guide's one State line: shown
// only while a ledgered regular file sits at the path AND the APPLIED
// artifact declares no seat. guide renders nothing.
func TestGuideRetainedLeafPromptState(t *testing.T) {
	root := activeLeafPromptRoot(t)
	if got := guideRetainedLeafPromptState(root); got != "" {
		t.Errorf("the applied artifact declares a seat: not retained; got %q", got)
	}
	undeclareLeafPromptSeat(t, root)
	quietDormantUpdate(t, root)
	if got := guideRetainedLeafPromptState(root); !strings.Contains(got, resolver.LeafPromptRelPath+" retained") {
		t.Errorf("a dormant applied roster beside a ledgered copy: the line is shown; got %q", got)
	}
	// An artifact that cannot be read settles nothing.
	replaceArtifactWithDirectory(t, root)
	if got := guideRetainedLeafPromptState(root); got != "" {
		t.Errorf("an unreadable artifact must not be read as dormant; got %q", got)
	}
}

// TestSeamRoster_LeafPromptOwnershipOverride pins the agreement between the
// source selection of the body-only leaf prompt (liveLeafPromptSource, which
// resolves the project's COMPLETE ownership-override map to learn the class
// of the leaf prompt SOURCE) and the ownership views that classify the
// GENERATED path afterwards — the apply classifier, doctor's re-render, the
// inventory and the prune floor. Every one of them knows the generated path
// as a platform_managed path of the render, so an override the classifier
// accepts is accepted by the source selection too: declaring a seat stays
// possible for an adopter who customized the ownership of the generated
// path. An override for a path no render produces is still rejected, by
// name, and an override for another valid path changes nothing here.
//
// Two further sentences README states are pinned here rather than left as
// prose: accept-platform has nothing to adopt at a project_owned copy (out
// of scope, the ledger untouched), and the override is known to a render
// only while a seat is declared — un-declaring the seat makes update and
// doctor refuse it as an unknown path until it is dropped, and the file is
// never touched or removed across that whole sequence.
func TestSeamRoster_LeafPromptOwnershipOverride(t *testing.T) {
	const generated = resolver.LeafPromptRelPath
	const own = "The adopter's own leaf prompt body; the declared seat runs on this.\n"

	// adoptOwnedLeafPrompt installs, then adopts the roster with one declared
	// seat while the generated path is raised to project_owned: the override
	// and the declaration land together, before the first render that
	// registers a seat. (An override for the path under a render with NO
	// declared seat is a different case: nothing is staged there, so no
	// ownership view knows the path, and the apply classifier rejects the
	// override by design — the fixture therefore never carries it into a
	// dormant render.)
	adoptOwnedLeafPrompt := func(t *testing.T) string {
		t.Helper()
		root := t.TempDir()
		isolateUserRoster(t)
		seamInstallInto(t, root)
		writeRepoRoster(t, root, retainedOneDeclared)
		writeOwnershipOverrides(t, root, map[string]string{generated: string(ownership.ClassProjectOwned)})
		writeProfile(t, root, "profile: supervised\ncapabilities:\n  - core/review-roster\n")
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("adopt the roster with the generated path project_owned: %v\n%s", err, out)
		}
		// The second update the fixture needs before doctor is judged (see
		// activeLeafPromptRoot: the stripped profile leaves opencode.jsonc
		// drifted after the FIRST update — a fixture artifact).
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("second update: %v\n%s", err, out)
		}
		return root
	}
	assertLeafPromptBytes := func(t *testing.T, root, want string) {
		t.Helper()
		if got, err := os.ReadFile(leafPromptPath(root)); err != nil || string(got) != want {
			t.Errorf("the file at %s must be exactly the adopter's bytes; got %q (err=%v), want %q", generated, got, err, want)
		}
	}
	// assertDoctorPreservesIt pins a doctor run on a project_owned copy that
	// differs from the render: HEALTHY, the path counted as preserved by the
	// ownership override (never drift), and the roster section active.
	assertDoctorPreservesIt := func(t *testing.T, root string) {
		t.Helper()
		out := seamDoctorOut(t, root)
		if !strings.Contains(out, "result: HEALTHY") {
			t.Errorf("doctor must be HEALTHY while the generated path is project_owned; out:\n%s", out)
		}
		if section := doctorSection(out, "managed-drift"); strings.Contains(section, "FAIL") || !strings.Contains(section, "project-preserved (ownership override)") {
			t.Errorf("doctor must count the path as preserved by the ownership override, never as drift; managed-drift section:\n%s", section)
		}
		if section := doctorSection(out, "review-roster"); strings.Contains(section, "FAIL") || strings.Contains(section, "retained: ") {
			t.Errorf("an active roster beside a project_owned copy: the review-roster section neither FAILs nor calls the copy retained; section:\n%s", section)
		}
	}

	t.Run("project_owned override: seeded when absent, then never overwritten", func(t *testing.T) {
		root := adoptOwnedLeafPrompt(t)
		assertLeafPromptIsLeafBody(t, root)
		assertDeclaredSeatReferencesLeafPrompt(t, root)
		doctorManagedDriftClean(t, root)

		if err := os.WriteFile(leafPromptPath(root), []byte(own), 0o644); err != nil {
			t.Fatalf("plant the adopter's edit: %v", err)
		}
		// The preview says what the live run does: the file is preserved.
		withDryRun(t, true)
		dry, dryErr := seamUpdateOut(t, root)
		withDryRun(t, false)
		if dryErr != nil || !strings.Contains(dry, "Would PRESERVE — your file, left untouched") || !strings.Contains(dry, "  "+generated+"\n") {
			t.Errorf("update --dry-run must preview the project_owned copy as preserved; err=%v out:\n%s", dryErr, dry)
		}
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("update over a project_owned copy: %v\n%s", err, out)
		} else if !strings.Contains(out, "project-preserved") {
			t.Errorf("update's summary must count the copy as project-preserved; out:\n%s", out)
		}
		assertLeafPromptBytes(t, root, own)
		assertDeclaredSeatReferencesLeafPrompt(t, root)
		assertDoctorPreservesIt(t, root)
		if rep, err := computeSeamDrift(root); err != nil {
			t.Fatalf("compute seam drift: %v", err)
		} else if slices.Contains(rep.drifted, generated) || slices.Contains(rep.missing, generated) || slices.Contains(rep.unexpected, generated) {
			t.Errorf("a project_owned copy is neither drifted, missing nor unexpected; drifted=%v missing=%v unexpected=%v", rep.drifted, rep.missing, rep.unexpected)
		}
	})

	t.Run("project_owned override: the adopter's own file is kept as it is", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		seamInstallInto(t, root)
		if err := os.MkdirAll(filepath.Dir(leafPromptPath(root)), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(leafPromptPath(root), []byte(own), 0o644); err != nil {
			t.Fatalf("plant the adopter's file: %v", err)
		}
		writeRepoRoster(t, root, retainedOneDeclared)
		writeOwnershipOverrides(t, root, map[string]string{generated: string(ownership.ClassProjectOwned)})
		writeProfile(t, root, "profile: supervised\ncapabilities:\n  - core/review-roster\n")
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("adopt the roster beside the adopter's own file: %v\n%s", err, out)
		}
		assertLeafPromptBytes(t, root, own)
		// The harness never wrote this file, so nothing may vouch for it —
		// and nothing needs to: the adopter declared the path theirs.
		if _, recorded := leafPromptLedgerEntry(t, root); recorded {
			t.Errorf("no origin record may be recorded for a file the harness did not write")
		}
		assertDeclaredSeatReferencesLeafPrompt(t, root)
		// The second update the fixture needs before doctor is judged (as in
		// adoptOwnedLeafPrompt), and the ordinary rule keeps applying across it.
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("second update: %v\n%s", err, out)
		}
		assertLeafPromptBytes(t, root, own)
		assertDoctorPreservesIt(t, root)
		// accept-platform has nothing to adopt there (README states it): the
		// path is the adopter's by declaration, so it is out of scope, and
		// the refusal leaves the ledger and the file alone.
		storeBefore := storeJSON(t, root)
		ap, aerr := seamAcceptPlatformOut(t, root, generated)
		if aerr == nil || !strings.Contains(ap, "out-of-scope") || !strings.Contains(ap, string(ownership.ClassProjectOwned)) {
			t.Errorf("accept-platform must name a project_owned copy out of scope; err=%v out:\n%s", aerr, ap)
		}
		if got := storeJSON(t, root); got != storeBefore {
			t.Errorf("an out-of-scope refusal must leave the origin store byte-identical; before:\n%s\nafter:\n%s", storeBefore, got)
		}
		assertLeafPromptBytes(t, root, own)
	})

	t.Run("project_owned override: a non-regular entry is still refused", func(t *testing.T) {
		root := adoptOwnedLeafPrompt(t)
		if runtime.GOOS == "windows" {
			t.Skip("Mkfifo is Unix-only")
		}
		if err := os.Remove(leafPromptPath(root)); err != nil {
			t.Fatalf("remove the copy: %v", err)
		}
		if err := syscall.Mkfifo(leafPromptPath(root), 0o644); err != nil {
			t.Skipf("Mkfifo unsupported on this platform/sandbox (%v); cannot exercise a named pipe", err)
		}
		cfgBefore, err := os.ReadFile(filepath.Join(root, "opencode.jsonc"))
		if err != nil {
			t.Fatalf("read opencode.jsonc: %v", err)
		}
		refusal := "is a named pipe, not a regular file"
		var out string
		if out, err = seamUpdateOut(t, root); err == nil {
			t.Fatalf("update must refuse a non-regular entry under project_owned too; out:\n%s", out)
		}
		for _, want := range []string{generated, refusal, "Remove it by hand"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal must state %q; got %v", want, err)
			}
		}
		if got, rerr := os.ReadFile(filepath.Join(root, "opencode.jsonc")); rerr != nil || !bytes.Equal(got, cfgBefore) {
			t.Errorf("a refused update must not touch opencode.jsonc; err=%v", rerr)
		}
		// doctor reports the same refusal — and never opens the entry (bounded:
		// a regression is a failed timeout, not a hung run).
		var section string
		bounded(t, "doctor over a named pipe at the generated prompt path (project_owned)", func() {
			section = doctorSection(seamDoctorOut(t, root), "managed-drift")
		})
		if !strings.Contains(section, "FAIL") || !strings.Contains(section, generated) || !strings.Contains(section, refusal) || !strings.Contains(section, "Remove it by hand") {
			t.Errorf("doctor must FAIL managed-drift with the same refusal; section:\n%s", section)
		}
	})

	t.Run("control: an override for a path no render produces is still rejected", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		seamInstallInto(t, root)
		writeProfile(t, root, "profile: supervised\ncapabilities:\n  - core/review-roster\n")
		writeRepoRoster(t, root, retainedOneDeclared)
		const unknown = ".opencode/config/no-such-leaf-prompt.md"
		writeOwnershipOverrides(t, root, map[string]string{unknown: string(ownership.ClassProjectOwned)})
		out, err := seamUpdateOut(t, root)
		if err == nil {
			t.Fatalf("update must reject an override for a path no render produces; out:\n%s", out)
		}
		if !ownership.IsUnknownPathError(err) || !strings.Contains(err.Error(), unknown) {
			t.Errorf("the rejection must be the unknown-path error naming the path; got %v", err)
		}
		if !asRosterRenderError(err) {
			t.Errorf("the rejection comes from the roster's source selection, so doctor can report it as the roster's; got %v", err)
		}
		if _, serr := os.Stat(leafPromptPath(root)); !os.IsNotExist(serr) {
			t.Errorf("a refused update writes nothing; stat: %v", serr)
		}
		if section := doctorSection(seamDoctorOut(t, root), "managed-drift"); !strings.Contains(section, "FAIL") || !strings.Contains(section, "unknown path") || !strings.Contains(section, unknown) {
			t.Errorf("doctor must FAIL managed-drift on the same override; section:\n%s", section)
		}
	})

	t.Run("control: an override for another valid path changes nothing here", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		seamInstallInto(t, root)
		raw, err := os.ReadFile(filepath.Join(root, harnessProfileName))
		if err != nil {
			t.Fatalf("read the installed profile: %v", err)
		}
		if !strings.Contains(string(raw), "capabilities:\n") {
			t.Fatalf("fixture guard: the frozen recipe must carry a capabilities list")
		}
		writeProfile(t, root, strings.Replace(string(raw), "capabilities:\n", "capabilities:\n  - core/review-roster\n", 1))
		other := findLiveAuthoredPlatformManagedPath(t, root)
		const edit = "// hand-curated by the adopter\n"
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(other)), []byte(edit), 0o644); err != nil {
			t.Fatalf("hand-edit %s: %v", other, err)
		}
		writeRepoRoster(t, root, retainedOneDeclared)
		writeOwnershipOverrides(t, root, map[string]string{other: string(ownership.ClassProjectOwned)})
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("update with an override for %s: %v\n%s", other, err, out)
		}
		if got, rerr := os.ReadFile(filepath.Join(root, filepath.FromSlash(other))); rerr != nil || string(got) != edit {
			t.Errorf("the raised path is preserved by the ordinary rule; got %q (err=%v)", got, rerr)
		}
		// The generated copy is the ordinary platform_managed one: written,
		// ledgered, and a hand edit of it is overwritten.
		assertLeafPromptIsLeafBody(t, root)
		if _, recorded := leafPromptLedgerEntry(t, root); !recorded {
			t.Errorf("the harness wrote the body-only leaf prompt: its origin hash must be in the ledger")
		}
		_, eff, _, _, err := seamInventory(root)
		if err != nil {
			t.Fatalf("seam inventory: %v", err)
		}
		if entry, ok := eff[generated]; !ok || entry.Class != ownership.ClassPlatformManaged {
			t.Errorf("without an override of its own the generated path stays platform_managed; got %+v (ok=%v)", entry, ok)
		}
		if err := os.WriteFile(leafPromptPath(root), []byte("hand edit\n"), 0o644); err != nil {
			t.Fatalf("hand-edit the copy: %v", err)
		}
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("update over the hand edit: %v\n%s", err, out)
		}
		assertLeafPromptIsLeafBody(t, root)
		out := seamDoctorOut(t, root)
		if !strings.Contains(out, "result: HEALTHY") {
			t.Errorf("doctor must be HEALTHY; out:\n%s", out)
		}
		if section := doctorSection(out, "managed-drift"); strings.Contains(section, "FAIL") || !strings.Contains(section, "project-preserved (ownership override)") {
			t.Errorf("doctor counts the OTHER raised path as preserved and nothing as drift; managed-drift section:\n%s", section)
		}
	})

	t.Run("the prune floor judges by the classifier the apply used", func(t *testing.T) {
		root := adoptOwnedLeafPrompt(t)
		// The apply hands back the classifier it planned with, and the prune
		// floor asks THAT one: the generated path is known — project_owned.
		var cls *substrate.Classifier
		if _, _, err := seamApply(SeamApplyOptions{Target: root, Answers: installRenderAnswers(root), EffectiveClassifier: &cls}); err != nil {
			t.Fatalf("the apply must resolve the override it accepts: %v", err)
		}
		if cls == nil {
			t.Fatalf("a successful apply must hand back its classifier")
		}
		if c, ok := cls.Classify(generated); !ok || c.Class != ownership.ClassProjectOwned {
			t.Errorf("the prune floor must know the generated path as project_owned; got %+v (ok=%v)", c, ok)
		}
		// The floor, given that classifier and one pristine orphan, judges the
		// orphan as usual instead of degrading.
		var floor bytes.Buffer
		report := &substrate.ApplyReport{Orphans: []renderstate.OrphanFinding{{
			DestinationPath: ".opencode/skills/lost-skill/SKILL.md", DestinationState: renderstate.DestUnchanged,
		}}}
		applyPruneOrphans(&floor, root, cls, report, true)
		if strings.Contains(floor.String(), "classifier unavailable") || !strings.Contains(floor.String(), "would delete (byte-identical") {
			t.Errorf("given the apply's classifier the floor must judge the orphan as usual; out:\n%s", floor.String())
		}
		// With no apply classifier to ask, the same floor refuses everything.
		floor.Reset()
		applyPruneOrphans(&floor, root, nil, report, true)
		if !strings.Contains(floor.String(), "classifier unavailable") || strings.Contains(floor.String(), "would delete") {
			t.Errorf("with no apply classifier the floor must refuse-safe; out:\n%s", floor.String())
		}
		// A render that did not stage the path still does not know it: under
		// the same override it refuses, by name, and hands back nothing.
		undeclareLeafPromptSeat(t, root)
		var dormant *substrate.Classifier
		if _, _, err := seamApply(SeamApplyOptions{Target: root, Answers: installRenderAnswers(root), DryRun: true, EffectiveClassifier: &dormant}); !ownership.IsUnknownPathError(err) || !strings.Contains(err.Error(), generated) {
			t.Errorf("an override for the generated path is unknown to a render that stages nothing there; got %v", err)
		}
		if dormant != nil {
			t.Errorf("a refused apply must hand back no classifier; got %+v", dormant)
		}
	})

	t.Run("--prune-orphans does not degrade on the override", func(t *testing.T) {
		root := renderBaseline(t)
		writeProfile(t, root, "profile: minimal\noverlays: [orphan-test]\ncapabilities:\n  - core/review-roster\n")
		writeRepoRoster(t, root, retainedOneDeclared)
		writeOwnershipOverrides(t, root, map[string]string{generated: string(ownership.ClassProjectOwned)})
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("adopt the roster with the orphan-test pack: %v\n%s", err, out)
		}
		removeTestSkillSource(t, root, "ghost-skill")
		withPruneOrphans(t, true)
		out, err := runUpdateTarget(t, root)
		if err != nil {
			t.Fatalf("prune update: %v (out=%q)", err, out)
		}
		if strings.Contains(out, "classifier unavailable") || !strings.Contains(out, "deleted (byte-identical") {
			t.Errorf("the prune floor must accept the override the apply accepted and prune the orphan as usual; out:\n%s", out)
		}
	})

	// The boundary of the override's validity, exactly as README states it.
	// The generated path is known to a render only while a seat is declared:
	// un-declaring the seat leaves the override naming a path no render
	// stages, so update and doctor refuse it as an unknown path — by name,
	// the same rejection the control above pins for a path that never
	// existed — until the override is dropped with the declaration. The
	// file itself is the adopter's throughout: a refused update writes
	// nothing, a dormant one removes nothing.
	t.Run("the boundary: with no declared seat the same override is an unknown path until it is dropped, and the file is never removed", func(t *testing.T) {
		root := adoptOwnedLeafPrompt(t)
		if err := os.WriteFile(leafPromptPath(root), []byte(own), 0o644); err != nil {
			t.Fatalf("plant the adopter's edit: %v", err)
		}
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("update over a project_owned copy: %v\n%s", err, out)
		}
		assertLeafPromptBytes(t, root, own)
		undeclareLeafPromptSeat(t, root)

		if out, err := seamUpdateOut(t, root); !ownership.IsUnknownPathError(err) || !strings.Contains(err.Error(), generated) {
			t.Errorf("with no declared seat the override names a path no render stages: update must reject it as an unknown path, by name; err=%v out:\n%s", err, out)
		}
		assertLeafPromptBytes(t, root, own)
		if section := doctorSection(seamDoctorOut(t, root), "managed-drift"); !strings.Contains(section, "FAIL") || !strings.Contains(section, "unknown path") || !strings.Contains(section, generated) {
			t.Errorf("doctor must say the same; managed-drift section:\n%s", section)
		}

		// Dropping the override together with the declaration restores the
		// dormant render, and the copy — the adopter's bytes — stays as it
		// is: not refreshed, not removed, nothing said about it.
		if err := os.Remove(filepath.Join(root, ".vh-agent-harness", ownershipOverridesFileName)); err != nil {
			t.Fatalf("drop the override: %v", err)
		}
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("a dormant update without the override: %v\n%s", err, out)
		}
		assertLeafPromptBytes(t, root, own)
		doctorQuietOnLeafPrompt(t, root)
	})
}

// TestSeamRoster_OneOwnershipView pins the one-classifier rule at the seam:
// the source selection of the body-only leaf prompt, the apply step, doctor's
// managed-drift re-render, diff and the --prune-orphans floor all judge
// ownership through the ONE effective map of the render — core defaults, an
// overlay_extension rule for every path the ACTIVE overlays contributed, and
// the generated path while a seat is declared. None of them assembles the map
// again on its own.
//
// The defect this replaces: source selection resolved the project's COMPLETE
// override map against core defaults plus the generated path only, while the
// apply classifier also carries the overlay rules. So a declared seat plus a
// valid `project_owned` override for an ACTIVE overlay-contributed file — a
// raise the apply accepts — was refused by name as an unknown path, and an
// otherwise valid update failed. doctor's managed-drift re-render and the
// prune floor assembled the map again, each on its own, and refused the same
// override the apply had accepted.
//
// Fixture: the orphan-test pack contributes two ACTIVE skills (their sources
// stay in place), one declared seat, .opencode/skills/ghost-skill/SKILL.md
// raised to project_owned, and an adopter edit on that file.
func TestSeamRoster_OneOwnershipView(t *testing.T) {
	const overlayFile = ".opencode/skills/ghost-skill/SKILL.md"
	const own = "---\nname: ghost-skill\ndescription: the adopter's own edit of an overlay-contributed skill\n---\n\nThe adopter's bytes; the harness never overwrites them.\n"
	// A valid skill body, so doctor's skills lint has nothing to say about
	// the fixture: the raise, and nothing else, is what the test judges.
	fixtureSkill := func(skill string) string {
		return "---\nname: " + skill + "\ndescription: the " + skill + " test fixture skill\n---\n\nA test fixture body.\n"
	}

	// raisedOverlayRoot installs, writes the orphan-test pack (two skills) and
	// a profile selecting it beside the roster capability, declares one seat,
	// and writes the given overrides. Nothing is applied yet: the FIRST render
	// that registers the seat is the one that must accept the overrides.
	raisedOverlayRoot := func(t *testing.T, raises map[string]string) string {
		t.Helper()
		root := t.TempDir()
		isolateUserRoster(t)
		seamInstallInto(t, root)
		writeTestSkillPack(t, root, "ghost-skill", fixtureSkill("ghost-skill"))
		writeTestSkillPack(t, root, "lost-skill", fixtureSkill("lost-skill"))
		writeProfile(t, root, "profile: minimal\noverlays: [orphan-test]\ncapabilities:\n  - core/review-roster\n")
		writeRepoRoster(t, root, retainedOneDeclared)
		writeOwnershipOverrides(t, root, raises)
		return root
	}
	raised := map[string]string{overlayFile: string(ownership.ClassProjectOwned)}
	// adoptRaisedOverlay applies the fixture and plants the adopter's edit on
	// the raised overlay file: the first update seeds it (absent, project_owned
	// → seeded once from the platform default), the edit is the adopter's.
	adoptRaisedOverlay := func(t *testing.T) string {
		t.Helper()
		root := raisedOverlayRoot(t, raised)
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("a declared seat beside a valid override for an ACTIVE overlay file: update must succeed — the apply classifier knows the path; got %v\n%s", err, out)
		}
		if err := os.MkdirAll(filepath.Dir(renderedSkillFile(root, "ghost-skill")), 0o755); err != nil {
			t.Fatalf("mkdir the rendered skill dir: %v", err)
		}
		if err := os.WriteFile(renderedSkillFile(root, "ghost-skill"), []byte(own), 0o644); err != nil {
			t.Fatalf("plant the adopter's edit on the overlay file: %v", err)
		}
		return root
	}
	assertOverlayEditKept := func(t *testing.T, root string) {
		t.Helper()
		if got, err := os.ReadFile(renderedSkillFile(root, "ghost-skill")); err != nil || string(got) != own {
			t.Errorf("the raised overlay file must carry exactly the adopter's bytes; got %q (err=%v)", got, err)
		}
	}
	assertDoctorAgrees := func(t *testing.T, root string) {
		t.Helper()
		out := seamDoctorOut(t, root)
		if !strings.Contains(out, "result: HEALTHY") {
			t.Errorf("doctor must agree with update — HEALTHY while an active overlay file is raised to project_owned; out:\n%s", out)
		}
		if section := doctorSection(out, "managed-drift"); strings.Contains(section, "FAIL") || !strings.Contains(section, "project-preserved (ownership override)") {
			t.Errorf("doctor must count the raised overlay file as preserved by the override, never as an unknown path or drift; managed-drift section:\n%s", section)
		}
	}

	t.Run("a declared seat: update accepts the override the apply accepts, and keeps the adopter's edit", func(t *testing.T) {
		root := adoptRaisedOverlay(t)
		// The first update succeeded: the seat's copy is the leaf body, the
		// raised path was seeded, and the edit on it stands.
		assertLeafPromptIsLeafBody(t, root)
		assertDeclaredSeatReferencesLeafPrompt(t, root)

		// The preview says what the live run does: the file is preserved.
		withDryRun(t, true)
		dry, dryErr := seamUpdateOut(t, root)
		withDryRun(t, false)
		if dryErr != nil || !strings.Contains(dry, "Would PRESERVE — your file, left untouched") || !strings.Contains(dry, "  "+overlayFile+"\n") {
			t.Errorf("update --dry-run must agree with update and preview the raised overlay file as preserved; err=%v out:\n%s", dryErr, dry)
		}
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("update over the adopter's edit of a raised overlay file: %v\n%s", err, out)
		} else if !strings.Contains(out, "project-preserved") {
			t.Errorf("update's summary must count the raised overlay file as project-preserved; out:\n%s", out)
		}
		assertOverlayEditKept(t, root)
		assertLeafPromptIsLeafBody(t, root)
		assertDeclaredSeatReferencesLeafPrompt(t, root)
		// The second update the fixture needs before doctor is judged (see
		// activeLeafPromptRoot: the stripped profile leaves opencode.jsonc
		// drifted after the FIRST update — a fixture artifact).
		assertDoctorAgrees(t, root)
		if rep, err := computeSeamDrift(root); err != nil {
			t.Fatalf("compute seam drift: %v", err)
		} else if slices.Contains(rep.drifted, overlayFile) || slices.Contains(rep.missing, overlayFile) || slices.Contains(rep.unexpected, overlayFile) {
			t.Errorf("a raised overlay file is neither drifted, missing nor unexpected; drifted=%v missing=%v unexpected=%v", rep.drifted, rep.missing, rep.unexpected)
		}
	})

	t.Run("control: an override for a path no render produces is still rejected, by name", func(t *testing.T) {
		const unknown = ".opencode/skills/no-such-skill/SKILL.md"
		root := raisedOverlayRoot(t, map[string]string{
			overlayFile: string(ownership.ClassProjectOwned),
			unknown:     string(ownership.ClassProjectOwned),
		})
		out, err := seamUpdateOut(t, root)
		if err == nil {
			t.Fatalf("update must reject an override for a path no render produces, even beside a valid one; out:\n%s", out)
		}
		if !ownership.IsUnknownPathError(err) || !strings.Contains(err.Error(), unknown) {
			t.Errorf("the rejection must be the unknown-path error naming THAT path; got %v", err)
		}
		if !asRosterRenderError(err) {
			t.Errorf("the rejection comes from the roster's source selection, so doctor can report it as the roster's; got %v", err)
		}
		if _, serr := os.Stat(leafPromptPath(root)); !os.IsNotExist(serr) {
			t.Errorf("a refused update writes nothing (leaf prompt); stat: %v", serr)
		}
		if _, serr := os.Stat(renderedSkillFile(root, "ghost-skill")); !os.IsNotExist(serr) {
			t.Errorf("a refused update writes nothing (the overlay file); stat: %v", serr)
		}
		if section := doctorSection(seamDoctorOut(t, root), "managed-drift"); !strings.Contains(section, "FAIL") || !strings.Contains(section, "unknown path") || !strings.Contains(section, unknown) {
			t.Errorf("doctor must FAIL managed-drift on the same override, naming the same path; section:\n%s", section)
		}
	})

	t.Run("--prune-orphans judges against the classifier the apply used", func(t *testing.T) {
		root := adoptRaisedOverlay(t)
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("update over the adopter's edit: %v\n%s", err, out)
		}
		// A sibling skill loses its source: it is the orphan. The raised
		// overlay file stays ACTIVE and is not the prune's business.
		removeTestSkillSource(t, root, "lost-skill")
		withPruneOrphans(t, true)
		out, err := runUpdateTarget(t, root)
		if err != nil {
			t.Fatalf("prune update under the override: %v (out=%q)", err, out)
		}
		if strings.Contains(out, "classifier unavailable") || !strings.Contains(out, "deleted (byte-identical") {
			t.Errorf("the prune floor must accept the override the apply accepted and prune the orphan as usual; out:\n%s", out)
		}
		if pathExists(t, renderedSkillFile(root, "lost-skill")) {
			t.Errorf("the byte-identical orphan must be pruned; still present at %s", renderedSkillFile(root, "lost-skill"))
		}
		assertOverlayEditKept(t, root)
	})

	// The doctor half of the rule, independent of the roster: with no declared
	// seat the apply always accepted this override — and doctor's re-render,
	// which assembled the map without the overlay rules, refused it.
	t.Run("no declared seat: doctor agrees with update on the same override", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		seamInstallInto(t, root)
		writeTestSkillPack(t, root, "ghost-skill", fixtureSkill("ghost-skill"))
		writeProfile(t, root, "profile: minimal\noverlays: [orphan-test]\n")
		writeOwnershipOverrides(t, root, raised)
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("update accepts an override for an active overlay file (the apply classifier knows it): %v\n%s", err, out)
		}
		if err := os.MkdirAll(filepath.Dir(renderedSkillFile(root, "ghost-skill")), 0o755); err != nil {
			t.Fatalf("mkdir the rendered skill dir: %v", err)
		}
		if err := os.WriteFile(renderedSkillFile(root, "ghost-skill"), []byte(own), 0o644); err != nil {
			t.Fatalf("plant the adopter's edit on the overlay file: %v", err)
		}
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("update over the adopter's edit: %v\n%s", err, out)
		}
		assertOverlayEditKept(t, root)
		assertDoctorAgrees(t, root)
		if _, serr := os.Stat(leafPromptPath(root)); !os.IsNotExist(serr) {
			t.Errorf("no declared seat: no leaf prompt is staged; stat: %v", serr)
		}
	})
}

// TestSeamRoster_NonRegularLeafPromptSource pins the inspect-first rule on
// the leaf prompt SOURCE while a declared seat is registered. The render
// classifies the entry at .opencode/agents/commit-reviewer-a.md with os.Lstat
// before anything opens it, so a named pipe there — or a symbolic link to
// one — never blocks `update`, `update --dry-run` or `doctor`, and none of
// them follows a symbolic link to whatever it points at: a symbolic link at
// a managed path is refused as the link (README.agent.md, golden rule 2),
// whatever its target is. Each refuses with the path, the kind and the remedy
// — doctor as a `managed-drift` FAIL under its render — and nothing is
// written: the copy, its ledger entry and the entry itself are as they were,
// and so is a regular file a link pointed at. A regular source behaves as
// before (control); once the source is a regular file again, `update` applies
// and doctor is clean.
func TestSeamRoster_NonRegularLeafPromptSource(t *testing.T) {
	const rel = resolver.LeafPromptSourceRelPath
	src := func(root string) string { return filepath.Join(root, filepath.FromSlash(rel)) }
	// beside is a path outside the managed trees, inside the fixture root.
	beside := func(t *testing.T, root, name string) string {
		t.Helper()
		dir := filepath.Join(root, "outside")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir beside the managed trees: %v", err)
		}
		return filepath.Join(dir, name)
	}
	// refuse asserts one row's refusal on a failed run.
	refuse := func(t *testing.T, err error, kind, what string) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s must refuse over %s at the leaf prompt source", what, kind)
		}
		for _, want := range []string{
			"seam: review roster: the leaf prompt source " + rel + " is " + kind + ", not a regular file",
			"nothing opened it",
			"`vh-agent-harness update` refuses and writes nothing",
			"Remove or move the entry aside by hand",
			"put the leaf prompt back as a regular file",
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: the refusal must state %q; got %v", what, want, err)
			}
		}
	}

	t.Run("control: a regular source behaves as before", func(t *testing.T) {
		root := activeLeafPromptRoot(t)
		before := leafPromptCopyBytes(t, root)
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("update over a regular leaf prompt source: %v\n%s", err, out)
		}
		assertLeafPromptIs(t, root, before, "the rendered leaf body, as before")
		doctorManagedDriftClean(t, root)
	})

	rows := []struct {
		name  string
		kind  string
		plant func(t *testing.T, root string) (untouched func(t *testing.T))
	}{
		{"a named pipe", "a named pipe", func(t *testing.T, root string) func(*testing.T) {
			if err := os.Remove(src(root)); err != nil {
				t.Fatalf("remove the regular source: %v", err)
			}
			mkfifo(t, src(root))
			return func(*testing.T) {}
		}},
		{"a symbolic link to a named pipe", "a symbolic link", func(t *testing.T, root string) func(*testing.T) {
			pipe := beside(t, root, "pipe")
			mkfifo(t, pipe)
			if err := os.Remove(src(root)); err != nil {
				t.Fatalf("remove the regular source: %v", err)
			}
			symlinkOrSkip(t, pipe, src(root))
			return func(t *testing.T) {
				if info, err := os.Lstat(pipe); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
					t.Errorf("the pipe the link points at must be left as planted; err=%v mode=%v", err, info)
				}
			}
		}},
		{"a symbolic link to a regular file", "a symbolic link", func(t *testing.T, root string) func(*testing.T) {
			// The target holds exactly the bytes the source held: a reader
			// that followed the link would notice nothing.
			raw, err := os.ReadFile(src(root))
			if err != nil {
				t.Fatalf("read the regular source: %v", err)
			}
			other := beside(t, root, "other.md")
			if err := os.WriteFile(other, raw, 0o644); err != nil {
				t.Fatalf("write the link's target: %v", err)
			}
			if err := os.Remove(src(root)); err != nil {
				t.Fatalf("remove the regular source: %v", err)
			}
			symlinkOrSkip(t, other, src(root))
			return func(t *testing.T) {
				if got, err := os.ReadFile(other); err != nil || !bytes.Equal(got, raw) {
					t.Errorf("the regular file the link points at must be untouched; err=%v", err)
				}
			}
		}},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			root := activeLeafPromptRoot(t)
			raw, err := os.ReadFile(src(root))
			if err != nil {
				t.Fatalf("read the regular source: %v", err)
			}
			before := leafPromptCopyBytes(t, root)
			entry, recorded := leafPromptLedgerEntry(t, root)
			if !recorded {
				t.Fatalf("fixture guard: the copy the harness wrote must carry a ledger entry")
			}
			untouched := row.plant(t, root)
			if info, lerr := os.Lstat(src(root)); lerr != nil || info.Mode().IsRegular() {
				t.Fatalf("fixture guard: a non-regular entry must sit at the source; err=%v mode=%v", lerr, info)
			}

			// update returns promptly and refuses.
			var uerr error
			bounded(t, "update over "+row.name+" at the leaf prompt source", func() { _, uerr = seamUpdateOut(t, root) })
			refuse(t, uerr, row.kind, "update")
			assertLeafPromptIs(t, root, before, "what it was before the refused update")
			if got, ok := leafPromptLedgerEntry(t, root); !ok || got != entry {
				t.Errorf("a refused update must leave the copy's ledger entry as it was; had %q (recorded), now %q (recorded=%v)", entry, got, ok)
			}
			untouched(t)

			// The dry-run preview is the refusal the live run gives.
			withDryRun(t, true)
			var dry string
			var derr error
			bounded(t, "update --dry-run over "+row.name+" at the leaf prompt source", func() { dry, derr = seamUpdateOut(t, root) })
			withDryRun(t, false)
			if derr == nil {
				t.Fatalf("update --dry-run must preview the refusal; out:\n%s", dry)
			}
			refuse(t, derr, row.kind, "update --dry-run")
			assertLeafPromptIs(t, root, before, "what it was before the refused preview")
			untouched(t)

			// doctor returns promptly and FAILs managed-drift with the path
			// and the kind (its render refuses the same way).
			var dout string
			bounded(t, "doctor over "+row.name+" at the leaf prompt source", func() { dout = seamDoctorOut(t, root) })
			if section := doctorSection(dout, "managed-drift"); !strings.Contains(section, "FAIL") || !strings.Contains(section, rel+" is "+row.kind+", not a regular file") {
				t.Errorf("doctor must FAIL managed-drift, naming the path and the kind; section:\n%s", section)
			}
			if !strings.Contains(dout, "result: UNHEALTHY") {
				t.Errorf("a refused render makes doctor UNHEALTHY; out:\n%s", dout)
			}
			if info, lerr := os.Lstat(src(root)); lerr != nil || info.Mode().IsRegular() {
				t.Errorf("the entry must be left as planted; err=%v mode=%v", lerr, info)
			}
			untouched(t)

			// Repaired by hand: the source is a regular file again, so
			// update applies and doctor is clean.
			if err := os.Remove(src(root)); err != nil {
				t.Fatalf("remove the entry: %v", err)
			}
			if err := os.WriteFile(src(root), raw, 0o644); err != nil {
				t.Fatalf("put the leaf prompt back as a regular file: %v", err)
			}
			if out, err := seamUpdateOut(t, root); err != nil {
				t.Fatalf("update once the source is a regular file again: %v\n%s", err, out)
			}
			assertLeafPromptIsLeafBody(t, root)
			doctorManagedDriftClean(t, root)
		})
	}
}
