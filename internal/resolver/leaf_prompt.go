package resolver

// Body-only leaf prompt for declared reviewer seats.
//
// OpenCode substitutes a `{file:<path>}` prompt reference with the RAW file,
// while a markdown agent (`.opencode/agents/<id>.md`) receives only the body
// below its YAML frontmatter. A declared seat is a config-block agent, so
// pointing it at the shipped leaf prompt file handed it the frontmatter too:
// a different system prompt from the shipped seat beside it (the H2 canary
// observed it). The seam therefore derives ONE body-only copy of the single
// source of truth and points every declared block at it; nothing is
// hand-maintained, so the copy changes on the next `update` whenever the
// rendered leaf prompt does.
//
// The pure strip lives here (no filesystem); the CLI seam owns reading the
// rendered leaf prompt and writing the copy (internal/cli/roster_seam.go).
//
// The copy is DERIVED while the compiled roster registers at least one
// declared seat and RETAINED, untouched, once none does: the harness never
// removes it, and re-declaring a seat refreshes it on the next `update`.

import (
	"bytes"
	"unicode/utf8"
)

const (
	// LeafPromptSourceRelPath is the shipped leaf prompt the body-only copy
	// is derived from, repo-relative: the one file whose body every shipped
	// seat shares (the corpus pins the leaf bodies byte-identical).
	LeafPromptSourceRelPath = ".opencode/agents/commit-reviewer-a.md"
	// LeafPromptRelPath is the generated (platform_managed) body-only copy,
	// repo-relative. It lives under .opencode/config/ — a directory OpenCode
	// loads no agent, command, skill, tool or plugin from — so the copy is
	// never mistaken for a definition of its own. It is derived on every
	// `update` while the compiled roster registers at least one declared seat
	// and kept as-is once none does; the harness never removes it.
	LeafPromptRelPath = ".opencode/config/commit-reviewer-leaf-prompt.md"
)

// LeafPromptBody strips EXACTLY the leading frontmatter block of a markdown
// agent prompt and returns the body that follows it, byte for byte. It is
// StripLeafPromptFrontmatter without the stripped flag: a prompt without a
// closed leading block comes back whole.
//
// The returned slice aliases raw.
func LeafPromptBody(raw []byte) []byte {
	body, _ := StripLeafPromptFrontmatter(raw)
	return body
}

// StripLeafPromptFrontmatter strips EXACTLY the leading frontmatter block of
// a markdown agent prompt and returns the body that follows it, byte for
// byte, plus stripped: whether a block was removed at all.
//
// The block is stripped only when the file opens with a frontmatter fence at
// byte zero — a line reading `---` (spaces or tabs may follow, then LF or CRLF)
// — AND a later line reads the same way (LF, CRLF, or end of file: the closing
// fence may be the last line). Everything after the closing fence's line break
// is the body, untouched: a body that itself carries `---` lines is never
// truncated, because the FIRST closing fence ends the block.
//
// A file with no opening fence, or whose opening fence is never closed, is
// returned UNCHANGED and stripped is false: a malformed prompt must never be
// cut down to a prefix of itself. (The empty body of a closed block with
// nothing behind it is the one empty result, with stripped true.) A caller
// that must tell "nothing was stripped" from "the body equals the file" —
// a body can legitimately open with `---` of its own — keys on stripped,
// never on the body's bytes.
//
// The returned slice aliases raw.
func StripLeafPromptFrontmatter(raw []byte) (body []byte, stripped bool) {
	rest, ok := bytes.CutPrefix(raw, []byte("---"))
	if !ok {
		return raw, false
	}
	// The opening fence: optional blanks, then a line break.
	rest = bytes.TrimLeft(rest, " \t")
	switch {
	case bytes.HasPrefix(rest, []byte("\n")):
		rest = rest[1:]
	case bytes.HasPrefix(rest, []byte("\r\n")):
		rest = rest[2:]
	default:
		// `---` with no line break behind it is not an opening fence.
		return raw, false
	}
	for {
		line, after, hasBreak := bytes.Cut(rest, []byte("\n"))
		if isFrontmatterFence(line) {
			if !hasBreak {
				// The closing fence is the last line: nothing follows it.
				return rest[len(rest):], true
			}
			return after, true
		}
		if !hasBreak {
			// End of file inside the block: the opening fence was never closed.
			return raw, false
		}
		rest = after
	}
}

// isFrontmatterFence reports whether one LF-terminated line (the `\r` of a
// CRLF still attached) is a frontmatter fence: `---`, optionally followed by
// blanks.
func isFrontmatterFence(line []byte) bool {
	line = bytes.TrimSuffix(line, []byte("\r"))
	line = bytes.TrimRight(line, " \t")
	return bytes.Equal(line, []byte("---"))
}

// ConfigFileRefContentAsDelivered returns content as OpenCode 1.19.6
// DELIVERS the text of a `{file:...}` reference — and of a markdown agent's
// body: with the leading and trailing ECMAScript whitespace trimmed — and
// the number of leading bytes that trim took off.
//
// OpenCode reads the referenced file and hands the result through `.trim()`
// (packages/opencode/src/config/variable.ts, `substitute`); a markdown
// agent's prompt is `md.content.trim()` (config/agent.ts). So what a seat
// receives is not the file's first byte whenever that byte is blank: a file
// of blank lines followed by `---` is delivered as a prompt that OPENS with
// `---`. A rule that must hold of the delivered prompt — such as "a
// body-only copy does not open with a frontmatter fence" — has to be judged
// on this view, never on the raw bytes. The file that is written stays byte
// for byte; only the judgement looks here.
//
// The set is JavaScript's `String.prototype.trim()`: ECMAScript WhiteSpace
// and LineTerminator — TAB, VT, FF, SP, NBSP, the byte-order mark U+FEFF,
// the Zs characters (U+1680, U+2000–U+200A, U+202F, U+205F, U+3000), LF,
// CR, LS U+2028 and PS U+2029. It is NOT Go's unicode.IsSpace: that one
// also trims U+0085 (NEL, which JavaScript keeps) and does not trim U+FEFF
// (which JavaScript trims).
//
// The returned slice aliases content.
func ConfigFileRefContentAsDelivered(content []byte) (delivered []byte, lead int) {
	for lead < len(content) {
		r, size := utf8.DecodeRune(content[lead:])
		if !isECMAScriptSpace(r) {
			break
		}
		lead += size
	}
	end := len(content)
	for end > lead {
		r, size := utf8.DecodeLastRune(content[:end])
		if !isECMAScriptSpace(r) {
			break
		}
		end -= size
	}
	return content[lead:end], lead
}

// isECMAScriptSpace reports whether r belongs to the set JavaScript's
// String.prototype.trim() removes (see ConfigFileRefContentAsDelivered).
func isECMAScriptSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', '\u00A0', '\uFEFF', '\u1680', '\u2028', '\u2029', '\u202F', '\u205F', '\u3000':
		return true
	}
	return r >= '\u2000' && r <= '\u200A'
}
