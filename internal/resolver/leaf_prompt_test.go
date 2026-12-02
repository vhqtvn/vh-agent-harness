package resolver

import (
	"bytes"
	"testing"

	corpus "github.com/vhqtvn/vh-agent-harness"
)

// utf8BOM is the UTF-8 byte-order mark. Behind it, a prompt's frontmatter
// fence is NOT at byte zero, so the strip must leave the file whole — and the
// seam must refuse it rather than write the raw file as a "body-only" copy.
const utf8BOM = "\xEF\xBB\xBF"

// TestLeafPromptBody_StripsExactlyTheLeadingFrontmatter pins the pure strip a
// declared seat's body-only prompt is derived with: exactly the leading
// `---`-delimited block goes, the body stays byte for byte, and a prompt that
// does not open with a CLOSED frontmatter block is returned whole — never cut
// down to a prefix of itself. Every row asserts the exact expected bytes and
// whether a block was stripped; there is NO generic invariant on what the
// body looks like, because a body may legitimately open with `---` of its own
// (the "body opens with its own fence" rows) — only the shipped prompt's body
// is asserted to open without one, in TestLeafPromptBody_DerivesTheShippedLeafBodies.
func TestLeafPromptBody_StripsExactlyTheLeadingFrontmatter(t *testing.T) {
	cases := []struct {
		name         string
		in           string
		want         string
		wantStripped bool
	}{
		{"frontmatter then body", "---\ndescription: x\n---\nBody line\n", "Body line\n", true},
		{"the body keeps its own --- lines", "---\ndescription: x\n---\nBody\n---\nmore\n", "Body\n---\nmore\n", true},
		{"a blank line behind the fence is the body's first byte", "---\ndescription: x\n---\n\n# Title\n", "\n# Title\n", true},
		{"a fence-looking value inside the block is not a fence", "---\ndescription: --- x\n---\nBody\n", "Body\n", true},
		{"empty body", "---\ndescription: x\n---\n", "", true},
		{"closing fence at end of file without a line break", "---\ndescription: x\n---", "", true},
		{"empty block, empty body", "---\n---\n", "", true},
		{"CRLF fences", "---\r\ndescription: x\r\n---\r\nBody\r\n", "Body\r\n", true},
		{"blanks may follow a fence", "--- \ndescription: x\n---\t\nBody\n", "Body\n", true},
		{"mixed line breaks", "---\r\ndescription: x\n---\r\nBody\n", "Body\n", true},

		// A body that opens with a fence of its own. The strip is exact and
		// reports stripped: the body's leading `---` is body text, not
		// frontmatter — the production seam refuses to serve it (it could not
		// be told from an unstripped file on the wire), but the pure strip
		// neither drops nor mistakes it.
		{"body opens with its own fence", "---\ndescription: x\n---\n---\nBody\n", "---\nBody\n", true},
		{"body opens with its own fence, CRLF", "---\r\ndescription: x\r\n---\r\n---\r\nBody\r\n", "---\r\nBody\r\n", true},
		{"body opens with a fence-looking line of its own", "---\ndescription: x\n---\n----\nBody\n", "----\nBody\n", true},

		// Everything below is NOT a closed leading frontmatter block: the
		// input comes back unchanged and nothing was stripped.
		{"no frontmatter", "# Title\nBody\n", "# Title\nBody\n", false},
		{"a --- line in a file with no opening fence", "# Title\n---\nBody\n", "# Title\n---\nBody\n", false},
		{"frontmatter not at byte zero", "\n---\ndescription: x\n---\nBody\n", "\n---\ndescription: x\n---\nBody\n", false},
		{"BOM-prefixed frontmatter is not at byte zero", utf8BOM + "---\ndescription: x\n---\nBody\n", utf8BOM + "---\ndescription: x\n---\nBody\n", false},
		{"BOM-prefixed, no frontmatter at all", utf8BOM + "# Title\nBody\n", utf8BOM + "# Title\nBody\n", false},
		{"unterminated block is left whole", "---\ndescription: x\nBody\n", "---\ndescription: x\nBody\n", false},
		{"an opening fence alone", "---", "---", false},
		{"an opening fence and a line break only", "---\n", "---\n", false},
		{"a block of dashes is not a fence", "----\ndescription: x\n---\nBody\n", "----\ndescription: x\n---\nBody\n", false},
		{"a fence must be alone on its line", "--- x\ndescription: x\n---\nBody\n", "--- x\ndescription: x\n---\nBody\n", false},
		{"empty input", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(tc.in)
			got, stripped := StripLeafPromptFrontmatter(raw)
			if string(got) != tc.want {
				t.Errorf("StripLeafPromptFrontmatter(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if stripped != tc.wantStripped {
				t.Errorf("stripped = %v, want %v (the input %s a closed leading block)", stripped, tc.wantStripped, map[bool]string{true: "opens with", false: "does not open with"}[tc.wantStripped])
			}
			// Whatever was stripped, what remains is the unchanged TAIL of
			// the input (the whole of it when nothing was stripped).
			if !bytes.HasSuffix(raw, got) {
				t.Errorf("the body must be the unchanged tail of the input; got %q", got)
			}
			// LeafPromptBody is the same strip without the flag.
			if body := LeafPromptBody(raw); !bytes.Equal(body, got) {
				t.Errorf("LeafPromptBody = %q, want the same body %q", body, got)
			}
		})
	}
}

// TestLeafPromptBody_UnterminatedBlockReturnsTheInputItself pins the aliasing
// contract the "unchanged" rows rely on: a prompt without a closed leading
// block comes back as the very slice that went in, so a caller can never
// mistake a cut-down copy for the whole file.
func TestLeafPromptBody_UnterminatedBlockReturnsTheInputItself(t *testing.T) {
	raw := []byte("---\ndescription: x\nBody but no closing fence\n")
	got, stripped := StripLeafPromptFrontmatter(raw)
	if stripped {
		t.Errorf("an unterminated block must report nothing stripped")
	}
	if len(got) != len(raw) || &got[0] != &raw[0] {
		t.Errorf("an unterminated block must return the input slice itself; got %q (len %d vs %d)", got, len(got), len(raw))
	}
}

// TestLeafPromptBody_DerivesTheShippedLeafBodies pins the derivation against
// the embedded corpus: the body-only copy of the shared leaf prompt (seat a)
// is the unchanged tail of the rendered file, opens with no frontmatter (a
// property of the SHIPPED prompt, asserted here and nowhere else), and is
// byte-identical to the body of every other shipped seat — so a declared seat
// runs the same prompt body as the shipped seat beside it.
func TestLeafPromptBody_DerivesTheShippedLeafBodies(t *testing.T) {
	if LeafPromptSourceRelPath != ".opencode/agents/commit-reviewer-a.md" {
		t.Fatalf("fixture guard: the body-only copy must derive from seat a; got %s", LeafPromptSourceRelPath)
	}
	if LeafPromptRelPath != ".opencode/config/commit-reviewer-leaf-prompt.md" {
		t.Fatalf("the body-only copy must live under the inert .opencode/config/ directory; got %s", LeafPromptRelPath)
	}
	read := func(id string) []byte {
		t.Helper()
		raw, err := corpus.CoreFS.ReadFile(corpus.CoreDir + "/.opencode/agents/" + id + ".md")
		if err != nil {
			t.Fatalf("read the shipped leaf prompt %s: %v", id, err)
		}
		return raw
	}
	raw := read("commit-reviewer-a")
	body, stripped := StripLeafPromptFrontmatter(raw)
	if !stripped {
		t.Fatalf("the shipped leaf prompt must open with a closed frontmatter block")
	}
	if len(bytes.TrimSpace(body)) == 0 {
		t.Fatalf("the shipped leaf prompt must carry a body")
	}
	if !bytes.HasSuffix(raw, body) {
		t.Errorf("the body-only copy must be the unchanged tail of the rendered leaf prompt")
	}
	if bytes.HasPrefix(body, []byte("---")) || bytes.HasPrefix(body, []byte(utf8BOM)) {
		t.Errorf("the shipped prompt's body-only copy must open with neither a frontmatter fence nor a byte-order mark; head %q", body[:min(len(body), 80)])
	}
	if bytes.HasPrefix(raw, []byte(utf8BOM)) {
		t.Errorf("the shipped leaf prompt must not open with a byte-order mark: its frontmatter fence would not be at byte zero")
	}
	for _, id := range []string{"commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d", "commit-reviewer-e"} {
		got, s := StripLeafPromptFrontmatter(read(id))
		if !s || !bytes.Equal(got, body) {
			t.Errorf("leaf prompt body of %s differs from commit-reviewer-a: a declared seat would not run the same review", id)
		}
	}
	// Determinism: the same bytes derive the same body.
	if again := LeafPromptBody(raw); !bytes.Equal(again, body) {
		t.Errorf("the derivation must be deterministic")
	}
}

// TestConfigFileRefContentAsDelivered pins the trim OpenCode 1.19.6 applies
// to the text of a `{file:...}` reference — and to a markdown agent's body —
// `.trim()`, JavaScript's whitespace set — as a pure function: exactly the
// leading and trailing ECMAScript whitespace goes, nothing else does, and
// the number of leading bytes is what a caller needs to describe what stood
// in front of the delivered text. The set is NOT Go's: U+0085 (NEL) is kept
// here and trimmed by unicode.IsSpace, and the byte-order mark is trimmed
// here and kept there.
func TestConfigFileRefContentAsDelivered(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want string // the delivered text
		lead int    // leading bytes trimmed
	}{
		{"empty", "", "", 0},
		{"no whitespace to trim", "---\ntitle\n---\nBody.", "---\ntitle\n---\nBody.", 0},
		{"one blank line, then a fence", "\n---\nBody.", "---\nBody.", 1},
		{"two blank lines (CRLF), then a fence", "\r\n\r\n---\nBody.", "---\nBody.", 4},
		{"spaces and tabs, then a fence", " \t \t---\nBody.", "---\nBody.", 4},
		{"vertical tab and form feed, then a fence", "\v\f---", "---", 2},
		{"a byte-order mark, then a fence", utf8BOM + "---\nBody.", "---\nBody.", 3},
		{"a byte-order mark, a space and a blank line, then a fence", utf8BOM + " \n---", "---", 5},
		{"no-break space, ideographic space and an em space (Zs), then a fence", "\u00A0\u3000\u2003---", "---", 8},
		{"every U+2000–U+200A, then a fence", "\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200A---", "---", 33},
		{"line separator and paragraph separator, then a fence", "\u2028\u2029---", "---", 6},
		{"OGHAM space mark (Zs), then a fence", "\u1680---", "---", 3},
		{"narrow no-break space and medium mathematical space (Zs), then a fence", "\u202F\u205F---", "---", 6},
		{"U+0085 (NEL) is NOT JavaScript whitespace", "\u0085---", "\u0085---", 0},
		{"zero-width space (Cf) is NOT whitespace", "\u200B---", "\u200B---", 0},
		{"a fence later in the text is not an opening fence", "\nBody line 1.\n---\nBody line 2.\n", "Body line 1.\n---\nBody line 2.", 1},
		{"trailing whitespace goes too", "Body.\n", "Body.", 0},
		{"trailing blank lines and spaces go too", "Body.\n\n  ", "Body.", 0},
		{"trailing byte-order mark goes too", "Body." + utf8BOM, "Body.", 0},
		{"both ends", "  Body.  ", "Body.", 2},
		{"whitespace only", " \t\n" + utf8BOM, "", 6},
		{"a byte-order mark only", utf8BOM, "", 3},
		{"prose is left alone", "You are the reviewer.\n", "You are the reviewer.", 0},
		{"an invalid UTF-8 byte is not whitespace", "\xff---", "\xff---", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := []byte(tc.in)
			got, lead := ConfigFileRefContentAsDelivered(in)
			if string(got) != tc.want {
				t.Errorf("delivered = %q, want %q", got, tc.want)
			}
			if lead != tc.lead {
				t.Errorf("lead = %d, want %d", lead, tc.lead)
			}
			if lead > len(in) {
				t.Fatalf("lead %d runs past the input (%d bytes)", lead, len(in))
			}
			// The view aliases the input, and the input is never written.
			if len(got) > 0 && &got[0] != &in[lead] {
				t.Errorf("the delivered text must alias the input at the lead")
			}
			if string(in) != tc.in {
				t.Errorf("the input must not be modified; got %q", in)
			}
		})
	}
	// The shipped leaf prompt, as the copy delivers it: a prose first line,
	// never a fence — the seam's guard is judged on this view.
	shipped, err := corpus.CoreFS.ReadFile(corpus.CoreDir + "/" + LeafPromptSourceRelPath)
	if err != nil {
		t.Fatalf("read the shipped leaf prompt: %v", err)
	}
	delivered, lead := ConfigFileRefContentAsDelivered(LeafPromptBody(shipped))
	if bytes.HasPrefix(delivered, []byte("---")) || bytes.HasPrefix(delivered, []byte(utf8BOM)) {
		t.Errorf("the shipped body, as delivered, must not open with a fence or a byte-order mark; got %q", delivered[:min(len(delivered), 40)])
	}
	if lead == 0 {
		t.Errorf("fixture guard: the shipped body is expected to open with a blank line below the frontmatter")
	}
	if !bytes.HasPrefix(delivered, []byte("You are the ")) {
		t.Errorf("the shipped body, as delivered, must open with its prose first line; got %q", delivered[:min(len(delivered), 40)])
	}
}
