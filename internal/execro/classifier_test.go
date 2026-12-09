package execro

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	"github.com/vhqtvn/vh-agent-harness/internal/runshape"
)

// TestClassify covers every classification branch called out in the exec-ro
// execution brief: valid git readonly, git mutations, external/relative/in-repo
// -C, valid non-git readonly, invalid/mutating non-git, and shell metacharacters.
//
// repoRoot is a t.TempDir() absolute path; the in-repo -C case uses a lexical
// subdir of it (classifyPath is purely lexical, so the subdir need not exist
// on disk).
func TestClassify(t *testing.T) {
	repoRoot := t.TempDir()
	repoSub := filepath.Join(repoRoot, "sub")

	tests := []struct {
		name string
		cmd  string
		want bool // true = ALLOW, false = DENY
	}{
		// Valid git readonly.
		{"git log ALLOW", "git log", true},
		{"git log --oneline ALLOW", "git log --oneline", true},
		{"git --no-pager show ALLOW", "git --no-pager show", true},
		{"git --no-pager log --oneline ALLOW", "git --no-pager log --oneline", true},
		{"git status ALLOW", "git status", true},
		{"git diff ALLOW", "git diff", true},
		{"git --help info ALLOW", "git --help", true},
		{"git --version info ALLOW", "git --version", true},

		// Reachability read-verbs (card perm-allowlist-readonly-git-reachability):
		// merge-base (incl. --is-ancestor) and rev-list (incl. --count and
		// <sha>..<sha> ranges) are object-graph queries the doctor
		// closeout-ledger reconciler needs. Pure reads — no object/index/ref
		// mutation. Subject to the same write-flag deny as other readonly verbs.
		{"git merge-base main origin/main ALLOW", "git merge-base main origin/main", true},
		{"git merge-base --is-ancestor HEAD main ALLOW", "git merge-base --is-ancestor HEAD main", true},
		{"git --no-pager merge-base main origin/main ALLOW", "git --no-pager merge-base main origin/main", true},
		{"git rev-list HEAD~10..HEAD ALLOW", "git rev-list HEAD~10..HEAD", true},
		{"git rev-list --count HEAD~10..HEAD ALLOW", "git rev-list --count HEAD~10..HEAD", true},
		{"git --no-pager rev-list --count HEAD..main ALLOW", "git --no-pager rev-list --count HEAD..main", true},

		// Git mutations (default-deny).
		{"git commit DENY", "git commit", false},
		{"git rm DENY", "git rm", false},
		{"git push DENY", "git push", false},
		{"git reset DENY", "git reset", false},
		{"git checkout DENY", "git checkout", false},
		// merge/merge-base distinction: `git merge` mutates (DENY), `git merge-base`
		// reads (ALLOW above). The classifier matches the FULL verb token, so the
		// two never collide — locking this here guards against a future prefix
		// matcher that would widen `git merge` through the merge-base allow.
		{"git merge DENY (mutation, distinct from merge-base)", "git merge", false},
		{"git tag DENY (mutation)", "git tag", false},
		{"git branch DENY (mutation)", "git branch", false},
		{"git rebase DENY (mutation)", "git rebase", false},
		{"git --no-pager commit DENY (mutation past global flag)", "git --no-pager commit", false},

		// Hyphenated mutating PLUMBING (F1 regression lock, twin of the JS test in
		// tests/scripts/forbidden-patterns-git-mutation.test.js). The classifier
		// matches the FULL verb token against GitMutationVerbsSet, so these full
		// hyphenated tokens must DENY. Without the explicit list entry, the
		// token would be unknown (not in GitReadonlyVerbs either) and STILL
		// default-deny — but listing them as mutation verbs is the fail-closed
		// strengthening AND keeps the Go set in lockstep with the JS regex
		// (which shares GitMutationVerbs). Each shares a mutation-verb prefix;
		// read-only merge-base is the only merge-* ALLOWED (above).
		{"git checkout-index DENY (plumbing)", "git checkout-index --all", false},
		{"git checkout--worker DENY (plumbing)", "git checkout--worker --prefix=.", false},
		{"git commit-graph DENY (plumbing)", "git commit-graph write", false},
		{"git merge-file DENY (plumbing)", "git merge-file a b c", false},
		{"git merge-tree DENY (plumbing)", "git merge-tree --write-tree A B", false},
		{"git merge-octopus DENY (plumbing)", "git merge-octopus b1 b2 b3", false},
		{"git update-index DENY (plumbing)", "git update-index --add x", false},
		{"git add--interactive DENY (plumbing)", "git add--interactive", false},

		// Config/exec-affecting git globals MUST hard-deny before the readonly
		// verb is ever allowed (exec-ro is allowlisted in opencode.jsonc, so it
		// cannot prompt; these globals can execute arbitrary programs via git
		// config / helper binaries). See TestClassify_ConfigGlobalDeny for the
		// notice-naming assertions. B-F1 regression: the original bypass ran
		// `git -c diff.external=/usr/bin/touch diff` and reached the verb allow.
		{"git -c diff.external=/usr/bin/touch diff DENY (B-F1)", "git -c diff.external=/usr/bin/touch diff", false},
		{"git -c core.editor=/usr/bin/vim commit DENY", "git -c core.editor=/usr/bin/vim commit", false},
		{"git -c alias.x='!/usr/bin/touch' log DENY", "git -c alias.x='!/usr/bin/touch' log", false},
		{"git --config-env=diff.external=MYVAR diff DENY", "git --config-env=diff.external=MYVAR diff", false},
		{"git --exec-path diff DENY", "git --exec-path diff", false},
		{"git --exec-path=/x diff DENY", "git --exec-path=/x diff", false},

		// External -C (default-deny + notice).
		{"git -C /external status DENY", "git -C /external status", false},
		{"git -C ../ diff DENY (relative)", "git -C ../ diff", false},
		{"git --git-dir=/external/x status DENY", "git --git-dir=/external/x status", false},

		// Relative -C (default-deny + notice).
		{"git -C ./sub status DENY (relative)", "git -C ./sub status", false},
		{"git -C . commit DENY (relative)", "git -C . commit", false},

		// In-project -C (absolute path under repoRoot) ALLOW.
		{"git -C <repoRoot> status ALLOW", "git -C " + repoRoot + " status", true},
		{"git -C <repoRoot/sub> log ALLOW", "git -C " + repoSub + " log", true},

		// Valid non-git readonly.
		{"ls -la ALLOW", "ls -la", true},
		{"ls ALLOW", "ls", true},
		{"jq . foo.json ALLOW", "jq . foo.json", true},
		{"grep foo bar ALLOW", "grep foo bar", true},
		{"rg pattern ALLOW", "rg pattern", true},
		{"wc -l file ALLOW", "wc -l file", true},
		{"head -n 5 file ALLOW", "head -n 5 file", true},
		{"find . -name x ALLOW", "find . -name x", true},

		// Invalid/mutating non-git (default-deny).
		{"npm install DENY", "npm install", false},
		{"rm foo DENY", "rm foo", false},
		{"curl http://x DENY", "curl http://x", false},
		{"python script.py DENY", "python script.py", false},

		// Shell metacharacters (conservative deny).
		{"git log | grep foo DENY (pipe)", "git log | grep foo", false},
		{"echo $(pwd) DENY (dollar)", "echo $(pwd)", false},
		{"cat a > b DENY (redirect)", "cat a > b", false},
		{"a && b DENY (ampersand)", "a && b", false},
		{"a ; b DENY (semicolon)", "a ; b", false},
		{"echo hi DENY (no metachar, but echo is readonly) ALLOW", "echo hi", true},

		// Empty.
		{"empty DENY", "", false},
		{"whitespace-only DENY", "   ", false},

		// The string form re-splits an argument that carries whitespace, so
		// `--format="%H %s"` arrives here as two tokens. For these two rows that
		// is harmless — neither token is a denied flag: the split leaves
		// `--format=%H` (allowed for a readonly verb) and an operand `%s`. The
		// split is NOT harmless in
		// general — it can also plant a terminator, as the rg rows in
		// TestClassifyExecRO show — which is why exec-ro no longer calls the
		// string form. These rows characterise the retained string-only
		// reference; the real-argv behaviour of exec-ro is pinned by the
		// TestClassifyExecRO* tests below.
		{"git log --format=%H %s ALLOW (space-split arg, readonly verb)", "git log --format=%H %s", true},
		{"git log --format=\"%H %s\" ALLOW (quoted space-split arg)", "git log --format=\"%H %s\"", true},

		// b-F1 write-flag: git readonly verbs accept subcommand flags that write
		// a file (--output) or invoke an external program (--ext-diff). exec-ro
		// must DENY them (presence alone is fatal, both the = and bare forms).
		// See TestClassify_WriteFlagDeny for the notice-naming assertions.
		{"git diff --output=README.agent.md DENY (b-F1 = form)", "git diff --output=README.agent.md", false},
		{"git diff --output README.agent.md DENY (b-F1 space form)", "git diff --output README.agent.md", false},
		{"git show --output=/tmp/x DENY (other readonly verb)", "git show --output=/tmp/x", false},
		{"git log --output=foo DENY (other readonly verb)", "git log --output=foo", false},
		{"git diff --ext-diff DENY (external driver)", "git diff --ext-diff", false},
		{"git show --ext-diff=foo DENY (= form of ext-diff)", "git show --ext-diff=foo", false},
		// Controls: write-flags absent, readonly verb stays ALLOW.
		{"git diff HEAD ALLOW (control, no write-flag)", "git diff HEAD", true},
		{"git diff --stat ALLOW (control, --stat is not a write-flag)", "git diff --stat", true},
		{"git diff --output-dir=x ALLOW (control, --output-dir is not --output)", "git diff --output-dir=x", true},

		// grep -O / --open-files-in-pager: runs a pager binary over the matching
		// FILES (prompt-free exec via the allowlisted path — same class as
		// --ext-diff). Presence alone is fatal across bare -O (default pager),
		// the stuck short -O<binary> form (verified git accepts it), bare
		// --open-files-in-pager (default pager), and --open-files-in-pager=<binary>.
		// See TestClassify_WriteFlagDeny for the notice-naming assertions.
		{"git grep --open-files-in-pager=/usr/bin/touch foo DENY (= form)", "git grep --open-files-in-pager=/usr/bin/touch foo", false},
		{"git grep --open-files-in-pager foo DENY (bare long, default pager)", "git grep --open-files-in-pager foo", false},
		{"git grep -O foo DENY (short bare form, default pager)", "git grep -O foo", false},
		{"git grep -O/usr/bin/touch foo DENY (short stuck form)", "git grep -O/usr/bin/touch foo", false},
		{"git grep -Oecho foo DENY (short stuck form, harmless binary)", "git grep -Oecho foo", false},

		// textconv/filter family: cat-file and diff/show/log run configured
		// diff/filter driver programs (config-gated external exec, same class
		// as --ext-diff). The DISABLE forms stay ALLOW (controls below).
		{"git cat-file --textconv HEAD DENY (textconv exec)", "git cat-file --textconv HEAD", false},
		{"git cat-file --filters HEAD DENY (filter exec)", "git cat-file --filters HEAD", false},
		{"git diff --textconv DENY (textconv on diff family)", "git diff --textconv", false},
		{"git log --textconv DENY (textconv on log)", "git log --textconv", false},

		// Controls: denying -O across readonly verbs must NOT false-trip on
		// grep's normal flags, on diff's -O<orderfile> (a read-only orderfile
		// read — the stuck -O prefix match is grep-scoped on purpose), on the
		// lowercase -o (only-matching), or on the DISABLE forms.
		{"git grep foo ALLOW (control, grep is readonly, no exec flag)", "git grep foo", true},
		{"git grep -i foo ALLOW (control, -i is not an exec flag)", "git grep -i foo", true},
		{"git grep -o foo ALLOW (control, lowercase -o is only-matching, not -O)", "git grep -o foo", true},
		{"git grep -l foo ALLOW (control, -l is files-with-matches)", "git grep -l foo", true},
		{"git log --oneline ALLOW (control, -O absent, --oneline unaffected)", "git log --oneline", true},
		{"git diff -Oorderfile.txt ALLOW (control, diff -O<orderfile> is read-only)", "git diff -Oorderfile.txt", true},
		{"git diff --no-textconv ALLOW (control, DISABLE form is safe)", "git diff --no-textconv", true},
		{"git diff --no-ext-diff ALLOW (control, DISABLE form is safe)", "git diff --no-ext-diff", true},

		// D-F1: non-git readonly binaries (find/sort/sed) accept flags that
		// delete files, execute a program, or write output to a file. exec-ro
		// MUST DENY them (presence alone is fatal). See
		// TestClassify_NonGitWriteFlagDeny for the notice-naming assertions.
		// Note: `\;`-terminated forms (find -execdir true \;, find -ok rm {} \;)
		// trip the `;` metachar gate first — they DENY either way; the clean
		// (no-`\;`) flag-naming cases live in TestClassify_NonGitWriteFlagDeny.
		{"find . -delete DENY (D-F1)", "find . -delete", false},
		{"find . -exec rm {} + DENY (D-F1, + is not a metachar)", "find . -exec rm {} +", false},
		{"find . -execdir true \\; DENY (D-F1, \\; trips ; metachar first)", "find . -execdir true \\;", false},
		{"find . -fls /path DENY (D-F1)", "find . -fls /path", false},
		{"find . -ok rm {} \\; DENY (D-F1, \\; trips ; metachar first)", "find . -ok rm {} \\;", false},
		{"sort -o out in DENY (D-F1)", "sort -o out in", false},
		{"sort -oout in DENY (D-F1, value attached to -o)", "sort -oout in", false},
		{"sort --output=out in DENY (D-F1)", "sort --output=out in", false},
		{"sed -n '10p' f DENY (D-F1, no --sandbox)", "sed -n '10p' f", false},
		{"sed -n --sandbox -i f DENY (D-F1, -i not blocked by --sandbox)", "sed -n --sandbox -i f", false},
		{"sed -n -i f DENY (D-F1, both missing --sandbox AND -i)", "sed -n -i f", false},
		// Controls: non-git read-only flags stay ALLOW.
		{"find . -name '*.go' ALLOW (control, D-F1)", "find . -name '*.go'", true},
		{"find . -type f ALLOW (control, D-F1)", "find . -type f", true},
		{"sort -n f ALLOW (control, D-F1)", "sort -n f", true},
		{"sort -k2 f ALLOW (control, D-F1)", "sort -k2 f", true},
		{"sed -n --sandbox '10,20p' f ALLOW (control, D-F1)", "sed -n --sandbox '10,20p' f", true},
		{"sed -n --sandbox 's/x/y/' f ALLOW (control, D-F1)", "sed -n --sandbox 's/x/y/' f", true},

		// rg: program-running flags. ripgrep executes the COMMAND named by
		// --pre (a preprocessor run over every searched file) and by
		// --hostname-bin (run to determine the system's hostname). rg is in the
		// readonly group as `rg *`, so under the allowlisted exec-ro path these
		// flags are a prompt-free exec vector — the non-git twin of git grep's
		// -O. Presence alone is fatal, bare and `=`-attached forms. See
		// TestClassify_NonGitWriteFlagDeny for the notice-naming assertions.
		{"rg --pre=./x.sh pat . DENY (rg exec flag, = form)", "rg --pre=./x.sh pat .", false},
		{"rg --pre ./x.sh pat . DENY (rg exec flag, space form)", "rg --pre ./x.sh pat .", false},
		{"rg --hostname-bin=./x.sh pat . DENY (rg exec flag, = form)", "rg --hostname-bin=./x.sh pat .", false},
		{"rg --hostname-bin ./x.sh pat . DENY (rg exec flag, space form)", "rg --hostname-bin ./x.sh pat .", false},
		{"rg -n --pre=x pat docs/ DENY (rg exec flag after an option)", "rg -n --pre=x pat docs/", false},
		// A `--` that ripgrep consumes as the VALUE of the option before it is
		// no terminator: ripgrep reads the next word as an option
		// (rgOptionConsumesNext).
		{"rg -e -- --pre=./x.sh pat . DENY (rg exec flag after a consumed terminator)", "rg -e -- --pre=./x.sh pat .", false},
		{"rg --regexp -- --hostname-bin=x pat . DENY (long value option, consumed terminator)", "rg --regexp -- --hostname-bin=x pat .", false},
		{"rg -ne -- --pre=x pat . DENY (cluster ending in a value letter)", "rg -ne -- --pre=x pat .", false},
		{"rg --maxdepth -- --pre=x pat . DENY (alias --maxdepth takes a value)", "rg --maxdepth -- --pre=x pat .", false},
		// Controls: plain searches stay ALLOW, the operand after the `--`
		// terminator included, and --pre-glob with no --pre (ripgrep: "This
		// flag has no effect if the --pre flag is not used").
		{"rg -n pat docs/ ALLOW (control, plain search)", "rg -n pat docs/", true},
		{"rg pat file ALLOW (control, plain search)", "rg pat file", true},
		{"rg -- --pre=x file ALLOW (control, operand after the terminator)", "rg -- --pre=x file", true},
		{"rg -q -- --pre=x file ALLOW (control, terminator after a no-value option)", "rg -q -- --pre=x file", true},
		{"rg --no-pcre2 -- --pre=x file ALLOW (control, a negation takes no value)", "rg --no-pcre2 -- --pre=x file", true},
		{"rg -e pat -- --pre=x ALLOW (control, terminator after an option's value)", "rg -e pat -- --pre=x", true},
		{"rg -ne5 -- --pre=x pat ALLOW (control, cluster-attached value then a real terminator)", "rg -ne5 -- --pre=x pat", true},
		{"rg -en -- --pre=x pat ALLOW (control, value letter not last in the cluster)", "rg -en -- --pre=x pat", true},
		{"rg -e -- -c README.agent.md ALLOW (control, consumed terminator and no flag)", "rg -e -- -c README.agent.md", true},
		// A word ripgrep reads as the VALUE of the option before it is an
		// operand, not an option: the next `--` is a real terminator.
		{"rg -e -e -- --pre=x f ALLOW (control, option-looking word read as a value)", "rg -e -e -- --pre=x f", true},
		// Boolean long options take no value: the `--` after them terminates.
		{"rg --null -- --pre=x file ALLOW (control, boolean long option)", "rg --null -- --pre=x file", true},
		{"rg --null-data -- --pre=x file ALLOW (control, boolean long option)", "rg --null-data -- --pre=x file", true},
		{"rg --passthru -- --pre=x file ALLOW (control, boolean long option)", "rg --passthru -- --pre=x file", true},
		{"rg --passthrough -- --pre=x file ALLOW (control, boolean long option)", "rg --passthrough -- --pre=x file", true},
		{"rg --print0 -- --pre=x file ALLOW (control, boolean long option)", "rg --print0 -- --pre=x file", true},
		{"rg --pre-glob *.sh pat . ALLOW (control, --pre-glob is not --pre)", "rg --pre-glob *.sh pat .", true},
		{"rg --no-config -n pat docs/ ALLOW (control, --no-config)", "rg --no-config -n pat docs/", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Classify(tt.cmd, repoRoot)
			if got.Allow != tt.want {
				t.Errorf("Classify(%q) Allow = %v, want %v; notice=%q", tt.cmd, got.Allow, tt.want, got.Notice)
			}
			// A DENIED verdict MUST carry a non-empty notice (opencode cannot
			// prompt for an allowlisted exec-ro invocation, so the notice is the
			// operator's only feedback).
			if !got.Allow && got.Notice == "" {
				t.Errorf("Classify(%q) denied with EMPTY notice — exec-ro must explain every deny", tt.cmd)
			}
		})
	}

	// Parity lock for the production path. runExecRo classifies the REAL argv
	// (ClassifyExecRO); this table drives the string form. For every row whose
	// command the shell would split on whitespace exactly as strings.Fields
	// does (no quotes, no backslashes, no newline), the argv-form verdict
	// must equal the table's expectation — so no must-deny row of this table
	// depends on the re-split the production path no longer performs.
	parity := 0
	for _, tt := range tests {
		if strings.ContainsAny(tt.cmd, "'\"\\\n") {
			continue
		}
		args := strings.Fields(tt.cmd)
		if got := ClassifyExecRO(args, repoRoot); got.Allow != tt.want {
			t.Errorf("ClassifyExecRO(%q) Allow = %v, want %v (parity with the string form); notice=%q", args, got.Allow, tt.want, got.Notice)
		}
		parity++
	}
	if parity < 100 {
		t.Errorf("parity lock covered only %d rows; the table shrank", parity)
	}
	t.Logf("argv-form parity lock covered %d rows of the decision table", parity)
}

// assertDenyFooterLadder checks the shared exec-ro deny-footer decision ladder
// that every DENY notice MUST carry. exec-ro is allowlisted in opencode.jsonc
// (opencode never prompts for it), so this footer is the ONLY routing guidance
// an agent receives at the deny moment — it MUST present the full read-only
// execution ladder (exec-ro → exec-sandbox → full exec) with the host-local +
// mode-floor caveats, and keep an actionable mutation pointer (bare command).
// DENY stays DENY: the footer routes, it never rewrites or auto-reruns.
func assertDenyFooterLadder(t *testing.T, notice string) {
	t.Helper()
	want := []string{
		"exec-ro is allowlisted in opencode.jsonc",
		"DENY stays DENY",
		"exec-sandbox",
		"active floor:",
		"does NOT follow a command into proxy or docker-compose",
		"proper executable/editing role",
		"invoke the bare command directly",
	}
	for _, w := range want {
		if !strings.Contains(notice, w) {
			t.Errorf("deny notice missing shared footer substring %q: %q", w, notice)
		}
	}
}

// TestClassify_DenyNoticeFooter asserts every deny notice carries the decision
// ladder footer. This is the operator-facing contract: exec-ro can only
// hard-deny (opencode never prompts for it), so the footer is the ONLY routing
// guidance an agent sees at the deny moment. It also locks that a repo with no
// exec_sandbox floor (a bare tempdir) renders the floor as "none" — the ladder
// must be specific, never claim a floor or grant that does not exist.
func TestClassify_DenyNoticeFooter(t *testing.T) {
	repoRoot := t.TempDir()
	denied := []string{
		"git commit",
		"npm install",
		"git log | grep foo",
		"git -C /external status",
		"nonexistent-binary",
	}
	for _, cmd := range denied {
		got := Classify(cmd, repoRoot)
		if got.Allow {
			t.Errorf("Classify(%q) unexpectedly allowed", cmd)
			continue
		}
		assertDenyFooterLadder(t, got.Notice)
	}
	// A repo with no exec_sandbox block (bare tempdir → FindMinMode returns "")
	// must render the floor as "none". The ladder must NOT claim universal
	// grant or floor availability (preserved/upgrade run-shapes may lack it).
	got := Classify("git commit", repoRoot)
	if !strings.Contains(got.Notice, "active floor: none") {
		t.Errorf("deny notice with no floor should render 'active floor: none': %q", got.Notice)
	}
}

// TestClassify_DenyNoticeFooter_NamedFloor pins the NON-"none" branch of the
// floor-aware deny footer landed in commit 2b903a1: when repoRoot carries a
// real .vh-agent-harness/run-shape.yml with exec_sandbox.min_mode set to a
// non-empty value, activeFloor (via runshape.FindMinMode) MUST surface that
// named floor in the deny footer instead of "none". The sibling
// TestClassify_DenyNoticeFooter above pins only the "none" branch (bare
// tempdir, no run-shape); this test pins the load-bearing named-floor branch
// that was only manually verified when the footer became floor-aware.
//
// The fixture mirrors the real on-disk schema that runshape.LoadMinMode /
// FindMinMode decode (exec_sandbox decoded as a generic map, min_mode looked
// up as a string — see internal/runshape.runShapeYAML / minModeYAML and
// runshape.TestFindMinMode, which uses the identical minimal fixture). We use
// the package's exported DirName / FileName constants so the fixture lands
// exactly where FindMinMode reads; no fields are invented. We do NOT exercise
// the MAX-over-chain walk here (that is runshape's own contract test) — this
// is a single-level fixture asserting the floor string reaches the footer.
func TestClassify_DenyNoticeFooter_NamedFloor(t *testing.T) {
	cases := []struct {
		name string
		mode string // a valid non-empty exec_sandbox.min_mode value
	}{
		{"strict", "strict"},
		{"best-effort", "best-effort"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repoRoot := t.TempDir()
			// Write the run-shape at <repoRoot>/.vh-agent-harness/run-shape.yml
			// using the real schema FindMinMode decodes. This is the same
			// minimal fixture runshape.TestFindMinMode writes.
			dir := filepath.Join(repoRoot, runshape.DirName)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatalf("mkdir %s: %v", dir, err)
			}
			body := "exec_sandbox:\n  min_mode: " + tc.mode + "\n"
			if err := os.WriteFile(filepath.Join(dir, runshape.FileName), []byte(body), 0o644); err != nil {
				t.Fatalf("write run-shape: %v", err)
			}
			// Same DENY command shape the existing "none" assertion uses (a
			// repo mutation → DENY); only the repoRoot differs (real floor).
			got := Classify("git commit", repoRoot)
			if got.Allow {
				t.Fatalf("Classify(%q) unexpectedly allowed under repoRoot with a floor", "git commit")
			}
			want := "active floor: " + tc.mode
			if !strings.Contains(got.Notice, want) {
				t.Errorf("deny notice with floor %q should render %q: %q", tc.mode, want, got.Notice)
			}
			// The shared decision-ladder footer must still be present.
			assertDenyFooterLadder(t, got.Notice)
		})
	}
}

// TestClassify_ConfigGlobalDeny locks the B-F1 fix: config/exec-affecting git
// globals (-c, --config-env, --exec-path) MUST hard-deny under exec-ro (which is
// allowlisted in opencode.jsonc and so cannot prompt), and the deny notice MUST
// name the offending flag so the operator knows which global tripped it. The
// notice must also carry the standard denyFooter bare-command suggestion.
//
// This is the exec-ro-ONLY divergence from shell-guard-core.js: bare
// `git -c ...` is path-blind in shell-guard and prompts through the normal
// permission table, so the JS global-flag registry is intentionally left
// unrestricted there. The fix lives entirely in this Go classifier.
func TestClassify_ConfigGlobalDeny(t *testing.T) {
	repoRoot := t.TempDir()
	cases := []struct {
		cmd      string
		wantFlag string // the offending flag name that must appear in the notice
	}{
		{"git -c diff.external=/usr/bin/touch diff", "-c"},
		{"git -c core.editor=/usr/bin/vim commit", "-c"},
		{"git -c alias.x='!/usr/bin/touch' log", "-c"},
		{"git --config-env=diff.external=MYVAR diff", "--config-env"},
		{"git --config-env diff.external=MYVAR diff", "--config-env"},
		{"git --exec-path diff", "--exec-path"},
		{"git --exec-path=/x diff", "--exec-path"},
	}
	for _, tc := range cases {
		t.Run(tc.cmd, func(t *testing.T) {
			got := Classify(tc.cmd, repoRoot)
			if got.Allow {
				t.Fatalf("Classify(%q) ALLOWED — config/exec global must hard-deny under exec-ro", tc.cmd)
			}
			if !strings.Contains(got.Notice, "'"+tc.wantFlag+"'") {
				t.Errorf("Classify(%q) deny notice does not name the offending flag %q: %q", tc.cmd, tc.wantFlag, got.Notice)
			}
			if !strings.Contains(got.Notice, "config/exec-affecting") {
				t.Errorf("Classify(%q) deny notice missing the config/exec-affecting rationale: %q", tc.cmd, got.Notice)
			}
			assertDenyFooterLadder(t, got.Notice)
		})
	}
}

// TestClassify_WriteFlagDeny locks the b-F1 write-flag fix: git readonly verbs
// (diff/show/log/...) accept SUBCOMMAND flags that write a file (--output, the
// prompt-free write vector) or invoke an external program (--ext-diff). Because
// exec-ro is allowlisted in opencode.jsonc (opencode never prompts for it), the
// presence of either flag MUST hard-deny before the readonly-verb ALLOW, and the
// deny notice MUST name the offending flag, state the read-only-contract
// violation, and carry the standard denyFooter bare-command suggestion. Both the
// `--flag=value` attached form and the bare `--flag` (space-separated value) form
// are denied (presence alone is fatal), mirroring the B-F1 config-global pattern.
//
// This is a verb-level HEURISTIC DENYLIST of the KNOWN write vectors, not a
// per-verb safe-flag allowlist (deferred); exec-sandbox is the authoritative
// layer for the long tail of unknown future flags.
func TestClassify_WriteFlagDeny(t *testing.T) {
	repoRoot := t.TempDir()
	cases := []struct {
		cmd      string
		wantFlag string // the offending flag name that must appear in the notice
	}{
		// --output (the b-F1 prompt-free write vector): both forms, multiple verbs.
		{"git diff --output=README.agent.md", "--output"},
		{"git diff --output README.agent.md", "--output"},
		{"git show --output=/tmp/x", "--output"},
		{"git log --output=foo", "--output"},
		// --ext-diff (external diff driver can execute a configured program).
		{"git diff --ext-diff", "--ext-diff"},
		{"git show --ext-diff=foo", "--ext-diff"},
		{"git log --ext-diff", "--ext-diff"},
		// --open-files-in-pager (grep: runs a pager binary over matching files).
		// Both the = attached form and the bare (default-pager) form.
		{"git grep --open-files-in-pager=/usr/bin/touch foo", "--open-files-in-pager"},
		{"git grep --open-files-in-pager foo", "--open-files-in-pager"},
		{"git grep --open-files-in-pager", "--open-files-in-pager"},
		// -O (grep short form): bare (default pager) and the stuck -O<binary>
		// form (verified git accepts and execs it).
		{"git grep -O foo", "-O"},
		{"git grep -O/usr/bin/touch foo", "-O"},
		{"git grep -Oecho foo", "-O"},
		// --textconv / --filters (cat-file + diff/show/log family): configured
		// diff/filter driver programs — config-gated external exec, same class
		// as --ext-diff. Found by the completeness sweep across all 12 readonly
		// verbs (the reviewer's original "exactly 4" claim missed these).
		{"git cat-file --textconv HEAD", "--textconv"},
		{"git cat-file --filters HEAD", "--filters"},
		{"git diff --textconv", "--textconv"},
		{"git log --textconv", "--textconv"},
		{"git show --textconv", "--textconv"},
	}
	for _, tc := range cases {
		t.Run(tc.cmd, func(t *testing.T) {
			got := Classify(tc.cmd, repoRoot)
			if got.Allow {
				t.Fatalf("Classify(%q) ALLOWED — write/exec subcommand flag must hard-deny under exec-ro", tc.cmd)
			}
			if !strings.Contains(got.Notice, "'"+tc.wantFlag+"'") {
				t.Errorf("Classify(%q) deny notice does not name the offending flag %q: %q", tc.cmd, tc.wantFlag, got.Notice)
			}
			if !strings.Contains(got.Notice, "read-only contract") {
				t.Errorf("Classify(%q) deny notice missing the read-only-contract rationale: %q", tc.cmd, got.Notice)
			}
			assertDenyFooterLadder(t, got.Notice)
		})
	}
}

// TestClassify_WriteFlagNoFalsePositive locks the controls: a readonly verb
// without a denylisted write-flag MUST still ALLOW. This guards against an
// over-broad flag match (e.g. treating --stat, --output-dir, or a bare ref/path
// as a write-flag) regressing the readonly surface.
func TestClassify_WriteFlagNoFalsePositive(t *testing.T) {
	repoRoot := t.TempDir()
	allow := []string{
		"git diff HEAD",
		"git diff --stat",
		"git diff --output-dir=x", // --output-dir is NOT --output
		"git show HEAD",
		"git log --oneline",
		"git diff --name-only",
		// grep normal flags must not be over-denied.
		"git grep foo",
		"git grep -i foo",
		"git grep -o foo", // lowercase -o (only-matching), NOT capital -O
		"git grep -l foo",
		"git grep -e foo -- bar", // -e pattern + pathspec sep, no exec flag
		// diff's -O<orderfile> is a read-only orderfile read (the grep-scoped
		// stuck -O match must NOT fire on diff).
		"git diff -Oorderfile.txt",
		// DISABLE forms of the exec-capable flags are safe and stay ALLOWED.
		"git diff --no-textconv",
		"git diff --no-ext-diff",
	}
	for _, cmd := range allow {
		got := Classify(cmd, repoRoot)
		if !got.Allow {
			t.Errorf("Classify(%q) denied — control case must ALLOW (false positive on write-flag scan?): %q", cmd, got.Notice)
		}
	}
}

// TestClassify_NonGitWriteFlagDeny locks the D-F1 fix: the non-git readonly
// binaries (find/sort/sed) accept flags that delete files, execute a program,
// or write output to a file. Because exec-ro is allowlisted in opencode.jsonc
// (opencode never prompts for it), the presence of such a flag MUST hard-deny
// after the readonly pattern match, and the deny notice MUST name the offending
// flag, state the read-only-contract violation, and carry the standard
// denyFooter bare-command suggestion. sed additionally requires --sandbox
// (which disables its e/r/w commands) AND independently denies -i (which
// --sandbox does NOT disable). Mirrors TestClassify_WriteFlagDeny for the git
// side. This is a binary-level HEURISTIC DENYLIST of the KNOWN non-git
// write/exec vectors; exec-sandbox is the authoritative layer for the long
// tail of unknown flags.
func TestClassify_NonGitWriteFlagDeny(t *testing.T) {
	repoRoot := t.TempDir()
	cases := []struct {
		cmd         string
		wantSubstr  string // a substring the notice MUST contain (flag or message)
		sandboxCase bool   // true = sed-without-sandbox case (assert "--sandbox" required message)
	}{
		// find write/exec flags (clean cases WITHOUT the `\;` terminator, which
		// would trip the `;` metachar gate first and bypass this scan).
		{"find . -delete", "'-delete'", false},
		{"find . -exec rm {} +", "'-exec'", false}, // `+` is NOT a metachar; reaches the scan
		{"find . -execdir true", "'-execdir'", false},
		{"find . -fls /path", "'-fls'", false},
		{"find . -ok echo {}", "'-ok'", false},
		{"find . -okdir true", "'-okdir'", false},
		{"find . -fprint /path", "'-fprint'", false},
		{"find . -fprint0 /path", "'-fprint0'", false},
		{"find . -fprintf /path %p", "'-fprintf'", false},
		// sort write flag.
		{"sort -o out in", "'-o'", false},
		{"sort -oout in", "'-o'", false},
		{"sort --output out in", "'--output'", false},
		{"sort --output=out in", "'--output'", false},
		// sed: --sandbox required (absent) — fires first regardless of -i.
		{"sed -n '10p' f", "--sandbox", true},
		{"sed -n 'w /path' f", "--sandbox", true}, // the b-F1-style sed write vector
		{"sed -n 'e cmd' f", "--sandbox", true},   // the sed exec vector
		{"sed -n -i f", "--sandbox", true},        // both missing; sandbox check fires first
		// sed: --sandbox present but -i present (the -i is NOT disabled by --sandbox).
		{"sed -n --sandbox -i f", "'-i'", false},
		{"sed -n --sandbox --in-place f", "'-i'", false},
		// rg: program-running flags (bare, `=`-attached, after an option, and
		// after a `--` an option before it consumed as its value).
		{"rg --pre=./x.sh pat .", "'--pre'", false},
		{"rg --pre ./x.sh pat .", "'--pre'", false},
		{"rg --hostname-bin=./x.sh pat .", "'--hostname-bin'", false},
		{"rg --hostname-bin ./x.sh pat .", "'--hostname-bin'", false},
		{"rg -n --pre=x pat docs/", "'--pre'", false},
		{"rg -e -- --pre=./x.sh pat .", "'--pre'", false},
		{"rg --regexp -- --hostname-bin=x pat .", "'--hostname-bin'", false},
	}
	for _, tc := range cases {
		t.Run(tc.cmd, func(t *testing.T) {
			got := Classify(tc.cmd, repoRoot)
			if got.Allow {
				t.Fatalf("Classify(%q) ALLOWED — non-git write/exec flag must hard-deny under exec-ro", tc.cmd)
			}
			if !strings.Contains(got.Notice, tc.wantSubstr) {
				t.Errorf("Classify(%q) deny notice does not contain expected substring %q: %q", tc.cmd, tc.wantSubstr, got.Notice)
			}
			if !strings.Contains(got.Notice, "read-only contract") {
				t.Errorf("Classify(%q) deny notice missing the read-only-contract rationale: %q", tc.cmd, got.Notice)
			}
			if tc.sandboxCase {
				if !strings.Contains(got.Notice, "requires --sandbox") {
					t.Errorf("Classify(%q) deny notice missing the '--sandbox required' message: %q", tc.cmd, got.Notice)
				}
			}
			assertDenyFooterLadder(t, got.Notice)
		})
	}
}

// TestClassify_NonGitWriteFlagNoFalsePositive locks the controls: a non-git
// readonly command WITHOUT a denylisted write/exec flag MUST still ALLOW. This
// guards against an over-broad flag match (e.g. treating find's `-name`/`-type`,
// sort's `-n`/`-k`, or a bare path as a write-flag) regressing the non-git
// readonly surface, and against the sed --sandbox requirement false-tripping on
// a safe `sed -n --sandbox ...` invocation.
func TestClassify_NonGitWriteFlagNoFalsePositive(t *testing.T) {
	repoRoot := t.TempDir()
	allow := []string{
		// find read-only predicates.
		"find . -name x",
		"find . -name '*.go'",
		"find . -type f",
		"find . -maxdepth 2 -name x",
		"find . -print",
		// sort read-only.
		"sort -n f",
		"sort -k2 f",
		"sort -r -u f",
		// sed with --sandbox (the only ALLOWED sed form). Note: the readonly
		// group entry is `sed -n *`, so --sandbox must come AFTER -n.
		"sed -n --sandbox '10,20p' f",
		"sed -n --sandbox 's/x/y/' f",
		// rg read-only searches: no program-running flag. The operand after
		// the `--` terminator is a pattern or a path, never an option.
		"rg -n pat docs/",
		"rg pat file",
		"rg -F /x/y docs/",
		"rg --no-config -n pat docs/",
		"rg --pre-glob *.sh pat .",
		"rg -- --pre=x file",
		// a real `--` terminator after a no-value option, after a negation,
		// after an option's value, and after a cluster-attached value
		"rg -q -- --pre=x file",
		"rg --no-pcre2 -- --pre=x file",
		"rg -e pat -- --pre=x",
		"rg -ne5 -- --pre=x pat",
		"rg -en -- --pre=x pat",
		"rg -e -- -c README.agent.md",
	}
	for _, cmd := range allow {
		got := Classify(cmd, repoRoot)
		if !got.Allow {
			t.Errorf("Classify(%q) denied — control case must ALLOW (false positive on non-git write-flag scan?): %q", cmd, got.Notice)
		}
	}
}

// TestClassifyArgs locks the B1 fix: the argv-aware ClassifyArgs entrypoint
// (target + args) MUST run the per-binary write/exec flag denylist over the FULL
// argv slice, mirroring what Classify catches via strings.Fields. This is the
// regression guard for exec-sandbox's best-effort graceful-skip fallback, which
// previously called Classify(target) and lost the args — so `find . -delete`
// classified only the bare `find` (ALLOW) and the mutating payload executed
// unclassified via runDirect with NO kernel isolation. ClassifyArgs preserves
// the real argv so the denylist fires.
//
// The mutating cases (all MUST DENY) mirror the strings.Fields-driven cases in
// TestClassify / TestClassify_NonGitWriteFlagDeny; the ALLOW controls mirror
// TestClassify_NonGitWriteFlagNoFalsePositive. The refactor-equivalence
// sub-test locks that Classify("find . -delete") and ClassifyArgs("find", [...])
// return the SAME verdict (the refactor extracted a shared token-level core, so
// the two entrypoints must agree on identical argv).
func TestClassifyArgs(t *testing.T) {
	repoRoot := t.TempDir()

	t.Run("deny_mutating_args", func(t *testing.T) {
		denyCases := []struct {
			name   string
			target string
			args   []string
		}{
			// find: write/exec flags (the exact B1 reachable bypass payload).
			{"find -delete", "find", []string{".", "-delete"}},
			{"find -exec (plus terminator)", "find", []string{".", "-exec", "rm", "{}", "+"}},
			{"find -execdir", "find", []string{".", "-execdir", "true"}},
			{"find -fls", "find", []string{".", "-fls", "/path"}},
			// sort: write flag.
			{"sort -o", "sort", []string{"-o", "out", "in"}},
			{"sort --output", "sort", []string{"--output", "out", "in"}},
			{"sort --output=attached", "sort", []string{"--output=out", "in"}},
			// git: readonly verb + write/exec SUBCOMMAND flag (b-F1 vector).
			{"git diff --output=attached", "git", []string{"diff", "--output=x"}},
			{"git diff --output space", "git", []string{"diff", "--output", "x"}},
			{"git diff --ext-diff", "git", []string{"diff", "--ext-diff"}},
			{"git grep -O (pager exec)", "git", []string{"grep", "-O", "foo"}},
			// sed: --sandbox required (absent fires first); and the b-F1-style
			// sed write vector via the `w` command (only reachable as an arg
			// because the space in 'w /path' is a literal inside the arg, not
			// a token boundary in the argv form).
			{"sed without --sandbox", "sed", []string{"-n", "10p", "f"}},
			{"sed w-command write vector", "sed", []string{"-n", "w /path", "f"}},
			{"sed e-command exec vector", "sed", []string{"-n", "e cmd", "f"}},
			{"sed -i not blocked by --sandbox", "sed", []string{"-n", "--sandbox", "-i", "f"}},
			// rg: program-running flag (prompt-free exec through `rg *`).
			{"rg --pre", "rg", []string{"--pre=./x.sh", "pat", "."}},
			{"rg --hostname-bin", "rg", []string{"--hostname-bin", "./x.sh", "pat", "."}},
			// git mutations (default-deny at the verb level).
			{"git commit", "git", []string{"commit"}},
			{"git push", "git", []string{"push"}},
		}
		for _, tc := range denyCases {
			t.Run(tc.name, func(t *testing.T) {
				got := ClassifyArgs(tc.target, tc.args, repoRoot)
				if got.Allow {
					t.Fatalf("ClassifyArgs(%q, %v) ALLOWED — mutating args must hard-deny (B1 bypass)", tc.target, tc.args)
				}
				if got.Notice == "" {
					t.Fatalf("ClassifyArgs(%q, %v) denied with EMPTY notice — exec-ro must explain every deny", tc.target, tc.args)
				}
			})
		}
	})

	// Option text carrying whitespace in ONE argument: the fallback runs the
	// command directly, with no kernel isolation, so the argv form gets the
	// same quoted-option guard as ClassifyExecRO. A whole-argument flag rule
	// cannot read inside `sort "-ro --output"` (-r, then -o with the file
	// name " --output").
	t.Run("deny_option_text_in_one_argument", func(t *testing.T) {
		optionText := []struct {
			name   string
			target string
			args   []string
		}{
			{"sort \"-ro --output\"", "sort", []string{"-ro --output"}},
			{"sort \"-ro out\" in", "sort", []string{"-ro out", "in"}},
			{"sort \"-nro out\" in", "sort", []string{"-nro out", "in"}},
			{"rg \"-e a b\" pat", "rg", []string{"-e a b", "pat"}},
			{"git log \"--grep a --output=b\"", "git", []string{"log", "--grep a --output=b"}},
			{"find . \"-name -delete\"", "find", []string{".", "-name -delete"}},
			// The whitespace set is the whole one the string form split on. This
			// entry point has no metacharacter gate, so a newline lands here too.
			{"sort \"-ro\\r--output\" (carriage return)", "sort", []string{"-ro\r--output"}},
			{"sort \"-n\u00a0-o\" in (no-break space)", "sort", []string{"-n\u00a0-o", "in"}},
			{"sort \"-k\\n2\" f (newline)", "sort", []string{"-k\n2", "f"}},
			{"git diff \"-O\\vx\" (vertical tab)", "git", []string{"diff", "-O\vx"}},
			{"git \"--git-d=/external x\" log (abbreviated global)", "git", []string{"--git-d=/external x", "log"}},
		}
		for _, tc := range optionText {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				got := ClassifyArgs(tc.target, tc.args, repoRoot)
				if got.Allow || !strings.Contains(got.Notice, "is option text that contains whitespace") {
					t.Errorf("ClassifyArgs(%q, %v) = %v; want the quoted-option deny: %q", tc.target, tc.args, got.Allow, got.Notice)
				}
			})
		}
	})

	t.Run("allow_readonly_controls", func(t *testing.T) {
		allowCases := []struct {
			name   string
			target string
			args   []string
		}{
			{"find readonly", "find", []string{".", "-name", "*.go"}},
			{"find readonly type", "find", []string{".", "-type", "f"}},
			{"sort readonly", "sort", []string{"-n", "f"}},
			{"git status", "git", []string{"status"}},
			{"git log oneline", "git", []string{"log", "--oneline"}},
			{"git diff HEAD", "git", []string{"diff", "HEAD"}},
			{"sed with --sandbox", "sed", []string{"-n", "--sandbox", "10,20p", "f"}},
			{"rg plain search", "rg", []string{"-n", "pat", "docs/"}},
			{"rg operand after terminator", "rg", []string{"--", "--pre=x", "file"}},
			// The guard passes whitespace inside an OPERAND, and inside the
			// value a long option carries after `=`, as data.
			{"sort operand with spaces", "sort", []string{"a -o b"}},
			{"git log format value with spaces", "git", []string{"log", "--format=%H %s"}},
			{"git log quoted grep operand", "git", []string{"log", "--grep", "a --output=b"}},
			{"rg quoted pattern operand", "rg", []string{"-e", "x -- y", "pat"}},
			// The value an option takes as the next argument, carrying
			// whitespace: the walker still classifies the path (in-repo here).
			{"git -C in-repo directory with spaces", "git", []string{"-C", filepath.Join(repoRoot, "a commit"), "log"}},
			// Whitespace inside an operand, in the other whitespace classes.
			{"sort operand with a no-break space", "sort", []string{"a\u00a0-o b"}},
			{"git log format value with a carriage return", "git", []string{"log", "--format=%H\r%s"}},
		}
		for _, tc := range allowCases {
			t.Run(tc.name, func(t *testing.T) {
				got := ClassifyArgs(tc.target, tc.args, repoRoot)
				if !got.Allow {
					t.Errorf("ClassifyArgs(%q, %v) denied — control case must ALLOW (false positive?): %q", tc.target, tc.args, got.Notice)
				}
			})
		}
	})

	t.Run("refactor_equivalence_Classify_vs_ClassifyArgs", func(t *testing.T) {
		// The refactor extracted a shared token-level core (classifyTokens);
		// Classify and ClassifyArgs must return IDENTICAL verdicts for argv
		// that split identically. `find . -delete` splits via strings.Fields
		// into ["find", ".", "-delete"], which equals the ClassifyArgs target
		// "find" + args [".", "-delete"]. Both must DENY (the B1 payload). We
		// compare both Allow AND Notice so the refactor cannot silently change
		// the notice wording either.
		strVerdict := Classify("find . -delete", repoRoot)
		argsVerdict := ClassifyArgs("find", []string{".", "-delete"}, repoRoot)
		if strVerdict.Allow != argsVerdict.Allow {
			t.Fatalf("refactor equivalence broken: Classify(\"find . -delete\").Allow=%v but ClassifyArgs(\"find\", [...]).Allow=%v",
				strVerdict.Allow, argsVerdict.Allow)
		}
		if strVerdict.Allow {
			t.Fatalf("refactor equivalence check used a case that should DENY but both ALLOWED — pick a mutating payload")
		}
		if strVerdict.Notice != argsVerdict.Notice {
			t.Fatalf("refactor equivalence broken: notices differ.\nClassify   : %q\nClassifyArgs: %q", strVerdict.Notice, argsVerdict.Notice)
		}
	})
}

// ---------------------------------------------------------------------------
// D-3 characterization tests for ACCEPTED HEURISTIC RESIDUALS.
//
// exec-ro is explicitly a fast string-level heuristic — the OS-level
// exec-sandbox is the authoritative layer. Some flag forms are intentionally
// NOT classified because the cost of false-tripping (denying a legit future
// flag) was judged higher than the cost of accepting the residual. These tests
// PIN THE CURRENT BEHAVIOR so a future tightening of the matcher has to update
// them DELIBERATELY. Each test is labeled "Accepted residual" so a future fix
// can find them by name.
//
// If you are TIGHTENING the matcher (closing one of these residuals), update
// the relevant test from ALLOW → DENY and document the rationale in the
// commit message. Do NOT silently relax these tests — they exist precisely to
// make a behavior change visible at review time.
// ---------------------------------------------------------------------------

// TestClassify_GitAttachedCIsAcceptedResidual (D-3 F6) characterizes the
// accepted residual in lookupGitGlobalFlag: git's -C flag is path-classified
// only in the SPACED form (`-C <path>`); the ATTACHED short form `-C<path>`
// (e.g. `git -C/tmp/out-of-repo diff`) is NOT recognized by the registry's
// `=`-split (which requires eqIdx > 2, i.e. `--long=val`), so it falls through
// as an unknown flag and the path is NOT classified.
//
// This is accepted because:
//  1. The verb is still extracted past the unrecognized flag — a mutation
//     hidden behind attached `-C<path>` is STILL caught (the
//     "attached -C/tmp/x commit DENY" sub-case locks this).
//  2. exec-ro is explicitly heuristic; exec-sandbox is the authoritative layer.
//  3. A fix would require maintaining equivalent attached-short-form semantics
//     in BOTH this Go classifier AND the JS shell-guard walker, plus parity
//     tests — not justified by the demonstrated benefit (the worst case is
//     "readonly verb runs against an external repo", not a mutation bypass).
//
// Kernel-independent. Documentation + characterization only; no production
// logic change.
func TestClassify_GitAttachedCIsAcceptedResidual(t *testing.T) {
	repoRoot := t.TempDir()
	cases := []struct {
		name string
		cmd  string
		want bool // true = ALLOW (residual accepted), false = DENY
	}{
		// ATTACHED -C<path>: NOT path-classified (the residual). Verb extraction
		// proceeds past the unrecognized flag; readonly verbs ALLOW against an
		// external path. This is the residual this test pins.
		{"attached -C/tmp/out-of-repo status ALLOW (residual)", "git -C/tmp/out-of-repo status", true},
		{"attached -C/tmp/out-of-repo log ALLOW (residual)", "git -C/tmp/out-of-repo log", true},
		{"attached -C/tmp/out-of-repo diff ALLOW (residual)", "git -C/tmp/out-of-repo diff", true},

		// SPACED -C <path>: IS path-classified (the contract). External paths
		// DENY. These controls confirm the residual is scoped to the attached
		// form, not a blanket misclassification of all -C.
		{"spaced -C /tmp/out-of-repo status DENY (external, contract)", "git -C /tmp/out-of-repo status", false},
		{"spaced -C /tmp/out-of-repo log DENY (external, contract)", "git -C /tmp/out-of-repo log", false},

		// ATTACHED -C<path> does NOT conceal mutations: the verb is still
		// extracted past it. This is the safety property that justifies
		// accepting the residual.
		{"attached -C/tmp/out-of-repo commit DENY (mutation still visible)", "git -C/tmp/out-of-repo commit", false},
		{"attached -C/tmp/out-of-repo push DENY (mutation still visible)", "git -C/tmp/out-of-repo push", false},

		// --git-dir=/external/path (long form, attached via '='): IS classified.
		// Only the short attached -C<path> form is the residual.
		{"--git-dir=/external/x status DENY (long attached, classified)", "git --git-dir=/external/x status", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Classify(tc.cmd, repoRoot)
			if got.Allow != tc.want {
				t.Errorf("Classify(%q) Allow = %v, want %v (residual characterization); notice=%q",
					tc.cmd, got.Allow, tc.want, got.Notice)
			}
			// A DENY must still carry a notice (the operator's only feedback).
			if !got.Allow && got.Notice == "" {
				t.Errorf("Classify(%q) denied with EMPTY notice", tc.cmd)
			}
		})
	}
}

// TestClassify_SedInPlaceAlphaSuffixIsAcceptedResidual (D-3 F7) characterizes
// the accepted residual in isSedInPlaceFlag: alpha-leading suffixes like
// `-ibak` or `-iX` are NOT matched (they look like an unknown `-iX` flag rather
// than `-i<backup-extension>`), so `sed -n --sandbox -ibak f` is ALLOWED even
// though `-ibak` is semantically a sed -i suffix with backup extension ".bak".
//
// This is accepted because:
//  1. The matcher prefers false-ALLOW over false-DENY here — a hypothetical
//     future `-iX` option in sed should not be over-denied as in-place edit.
//  2. exec-ro is explicitly heuristic; exec-sandbox is the authoritative layer.
//  3. sed under exec-ro STILL requires --sandbox (so the e/r/w commands are
//     disabled) — the residual is narrow: only the alpha-suffix -i form.
//
// NOTE: comments in isSedInPlaceFlag previously said "every -i form is denied"
// which CONTRADICTED the actual matcher. The comments are corrected; this test
// pins the ACTUAL behavior so the contradiction cannot silently reappear.
//
// Kernel-independent. Documentation + characterization only; no production
// logic change.
func TestClassify_SedInPlaceAlphaSuffixIsAcceptedResidual(t *testing.T) {
	repoRoot := t.TempDir()
	cases := []struct {
		name string
		cmd  string
		want bool // true = ALLOW (residual accepted), false = DENY
	}{
		// ALPHA-LEADING suffixes: NOT matched → accepted residual.
		// (Sed's suffix is a backup extension; "bak" is the canonical example.)
		{"sed -n --sandbox -ibak f ALLOW (residual, alpha suffix)", "sed -n --sandbox -ibak f", true},
		{"sed -n --sandbox -iSUFFIX f ALLOW (residual, alpha suffix)", "sed -n --sandbox -iSUFFIX f", true},
		{"sed -n --sandbox -iX f ALLOW (residual, single alpha)", "sed -n --sandbox -iX f", true},

		// NON-ALPHA-LEADING suffixes: ARE matched → DENY (the contract).
		// ".bak" starts with '.', '1' would start with a digit, '_' with underscore.
		{"sed -n --sandbox -i.bak f DENY (dotted suffix matched)", "sed -n --sandbox -i.bak f", false},
		{"sed -n --sandbox -i1 f DENY (digit suffix matched)", "sed -n --sandbox -i1 f", false},
		{"sed -n --sandbox -i_ f DENY (underscore suffix matched)", "sed -n --sandbox -i_ f", false},

		// BARE -i and --in-place: matched → DENY (the canonical in-place form).
		{"sed -n --sandbox -i f DENY (bare -i)", "sed -n --sandbox -i f", false},
		{"sed -n --sandbox --in-place f DENY (long form)", "sed -n --sandbox --in-place f", false},
		{"sed -n --sandbox --in-place=.bak f DENY (long attached)", "sed -n --sandbox --in-place=.bak f", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Classify(tc.cmd, repoRoot)
			if got.Allow != tc.want {
				t.Errorf("Classify(%q) Allow = %v, want %v (residual characterization); notice=%q",
					tc.cmd, got.Allow, tc.want, got.Notice)
			}
			if !got.Allow && got.Notice == "" {
				t.Errorf("Classify(%q) denied with EMPTY notice", tc.cmd)
			}
		})
	}
}

// TestClassifyExecRO pins the argv-true path runExecRo takes. The shell-
// metacharacter gate is unchanged (it runs on the space-joined command); the
// token classification runs on the real argv, so ONE argument that contains
// whitespace stays one token and cannot plant a `--` terminator ahead of a real
// program-executing flag — the re-split that Classify's string form performs
// would end the flag scan early and the backend would receive the flag.
func TestClassifyExecRO(t *testing.T) {
	repoRoot := t.TempDir()

	// The string form documents the weakness the argv form closes: the same
	// command as a joined string re-splits into a bare `--`.
	joined := Classify(`rg -e x -- y --pre=./x.sh f`, repoRoot)
	if !joined.Allow {
		t.Fatalf("string form unexpectedly denies the re-split command (notice %q); the control below would not show anything", joined.Notice)
	}
	got := ClassifyExecRO([]string{"rg", "-e", "x -- y", "--pre=./x.sh", "f"}, repoRoot)
	if got.Allow {
		t.Fatalf("ClassifyExecRO([rg -e 'x -- y' --pre=./x.sh f]) ALLOWED — a quoted operand must not end the flag scan")
	}
	if !strings.Contains(got.Notice, "'--pre'") {
		t.Errorf("deny notice must name the offending flag; got %q", got.Notice)
	}

	denyCases := []struct {
		name string
		args []string
	}{
		{"pre attached", []string{"rg", "--pre=./x.sh", "pat", "."}},
		{"pre spaced", []string{"rg", "--pre", "./x.sh", "pat"}},
		{"hostname-bin attached", []string{"rg", "--hostname-bin=./x.sh", "pat"}},
		{"hostname-bin spaced", []string{"rg", "--hostname-bin", "./x.sh", "pat"}},
		{"operand with a terminator then the flag", []string{"rg", "-e", "x -- y", "--pre=./x.sh", "f"}},
		// a `--` that ripgrep consumes as the VALUE of the option before it
		{"consumed terminator after -e", []string{"rg", "-e", "--", "--pre=./x.sh", "pat"}},
		{"consumed terminator after --regexp", []string{"rg", "--regexp", "--", "--hostname-bin=x", "pat"}},
		{"consumed terminator after a cluster", []string{"rg", "-ne", "--", "--pre=x", "pat"}},
		{"consumed terminator after --maxdepth", []string{"rg", "--maxdepth", "--", "--pre=x", "pat"}},
		{"find delete", []string{"find", ".", "-delete"}},
		{"sort output", []string{"sort", "-o", "out", "in"}},
		// getopt reads the value attached to -o, whatever it contains: the
		// string form re-split this ONE argument into the bare flag
		{"sort output with the value attached in one argument", []string{"sort", "-o out", "in"}},
		{"sort output attached", []string{"sort", "-oout", "in"}},
		{"git mutation", []string{"git", "commit", "-m", "x"}},
		{"git write flag", []string{"git", "diff", "--output=tmp/o"}},
		{"metachar in an argument still denies (unchanged gate)", []string{"rg", "-n", "a|b", "docs/"}},
		{"empty argument list", nil},
		{"only an empty argument", []string{""}},
	}
	for _, tc := range denyCases {
		tc := tc
		t.Run("deny/"+tc.name, func(t *testing.T) {
			verdict := ClassifyExecRO(tc.args, repoRoot)
			if verdict.Allow {
				t.Fatalf("ClassifyExecRO(%q) ALLOWED; want deny", tc.args)
			}
			if verdict.Notice == "" {
				t.Fatalf("ClassifyExecRO(%q) denied with EMPTY notice — exec-ro must explain every deny", tc.args)
			}
		})
	}

	allowCases := []struct {
		name string
		args []string
	}{
		{"plain search", []string{"rg", "-n", "pat", "docs/"}},
		{"operand with a terminator, no flag", []string{"rg", "-e", "x -- y", "pat"}},
		{"literal after the terminator", []string{"rg", "--", "--pre=x", "file"}},
		{"literal after a real terminator following a no-value option", []string{"rg", "-q", "--", "--pre=x", "file"}},
		{"literal after a real terminator following an option's value", []string{"rg", "-e", "pat", "--", "--pre=x"}},
		{"consumed terminator and no flag", []string{"rg", "-e", "--", "-c", "README.agent.md"}},
		// a word read as an option's value is an operand: the next `--` is a
		// real terminator
		{"option-looking word read as a value, then a real terminator", []string{"rg", "-e", "-e", "--", "--pre=x", "f"}},
		{"terminator after the boolean --null", []string{"rg", "--null", "--", "--pre=x", "file"}},
		{"terminator after the boolean --print0", []string{"rg", "--print0", "--", "--pre=x", "file"}},
		{"empty argument in the tail", []string{"rg", "pat", ""}},
		{"git log", []string{"git", "log", "--oneline", "-3"}},
		// The disclosed loosening: a flag-shaped fragment INSIDE a quoted
		// operand is not the flag. The string form re-splits it and denies
		// (`Classify` below); the real argv keeps it one argument.
		{"flag-shaped fragment inside a quoted operand is not the flag", []string{"git", "log", "--grep", "a --output=b"}},
	}
	for _, tc := range allowCases {
		tc := tc
		t.Run("allow/"+tc.name, func(t *testing.T) {
			verdict := ClassifyExecRO(tc.args, repoRoot)
			if !verdict.Allow {
				t.Errorf("ClassifyExecRO(%q) denied — control case must ALLOW: %q", tc.args, verdict.Notice)
			}
		})
	}
	// The same command as a joined string: the string form sees the fragment
	// and denies it. This is the behaviour the argv form replaces.
	if got := Classify(`git log --grep "a --output=b"`, repoRoot); got.Allow {
		t.Errorf("string form unexpectedly allows the re-split command; the loosening note above would be inaccurate")
	}
}

// TestReadToolExecFlagViolation pins the scope of the exec-gate backstop: rg's
// program-executing flags on the REAL argv, and nothing else.
func TestReadToolExecFlagViolation(t *testing.T) {
	deny := []struct {
		name string
		args []string
		flag string
	}{
		{"pre attached", []string{"rg", "--pre=./x.sh", "pat"}, "--pre"},
		{"pre spaced", []string{"rg", "--pre", "./x.sh", "pat"}, "--pre"},
		{"hostname-bin", []string{"rg", "--hostname-bin=./x.sh", "pat"}, "--hostname-bin"},
		{"operand with a terminator then the flag", []string{"rg", "-e", "x -- y", "--pre=x", "f"}, "--pre"},
		{"a -- consumed as the value of -e", []string{"rg", "-e", "--", "--pre=x", "f"}, "--pre"},
		{"a -- consumed as the value of --regexp", []string{"rg", "--regexp", "--", "--hostname-bin=x", "f"}, "--hostname-bin"},
	}
	for _, tc := range deny {
		tc := tc
		t.Run("deny/"+tc.name, func(t *testing.T) {
			flag, ok := ReadToolExecFlagViolation(tc.args)
			if !ok || flag != tc.flag {
				t.Fatalf("ReadToolExecFlagViolation(%q) = (%q,%v); want (%q,true)", tc.args, flag, ok, tc.flag)
			}
			if !strings.Contains(RgExecFlagRationale(flag), "COMMAND") {
				t.Errorf("rationale for %q must say what the flag runs: %q", flag, RgExecFlagRationale(flag))
			}
		})
	}
	allow := []struct {
		name string
		args []string
	}{
		{"plain search", []string{"rg", "-n", "pat", "docs/"}},
		{"literal after the terminator", []string{"rg", "--", "--pre=x", "file"}},
		{"literal after a real terminator following a no-value option", []string{"rg", "-q", "--", "--pre=x", "file"}},
		{"option-looking word read as a value, then a real terminator", []string{"rg", "-e", "-e", "--", "--pre=x", "f"}},
		{"terminator after the boolean --null", []string{"rg", "--null", "--", "--pre=x", "file"}},
		{"pre-glob", []string{"rg", "--pre-glob", "*.sh", "pat"}},
		{"find delete is not this rule", []string{"find", ".", "-delete"}},
		{"sort output is not this rule", []string{"sort", "-o", "out", "in"}},
		{"git write flag is not this rule", []string{"git", "diff", "--output=tmp/o"}},
		{"bash payload is not read", []string{"bash", "-c", "rg --pre=x pat"}},
		{"empty", nil},
	}
	for _, tc := range allow {
		tc := tc
		t.Run("allow/"+tc.name, func(t *testing.T) {
			if flag, ok := ReadToolExecFlagViolation(tc.args); ok {
				t.Fatalf("ReadToolExecFlagViolation(%q) = (%q,true); want no violation", tc.args, flag)
			}
		})
	}
}

// TestRgOptionConsumesNext pins the arity decision itself on the words the
// terminator logic turns on. It exercises the Go function and the Go tables
// only; it reads no file.
func TestRgOptionConsumesNext(t *testing.T) {
	cases := []struct {
		word string
		want bool
	}{
		{"-e", true},              // value-taking letter last in the cluster
		{"-ne", true},             //
		{"-en", false},            // the value letter carries the rest as its value
		{"-ne5", false},           //
		{"-q", false},             //
		{"--regexp", true},        //
		{"--regexp=x", false},     // value attached after `=`
		{"--null", false},         // boolean
		{"--null-data", false},    //
		{"--passthru", false},     //
		{"--passthrough", false},  //
		{"--print0", false},       //
		{"--no-such-flag", false}, // a negation takes none
		{"--no-config", false},    //
		{"--no-pre", false},       //
		{"--maxdepth", true},      // alias of --max-depth
		{"--some-new-flag", true}, // unknown long: value-taking, fail closed
		{"pat", false},            // operand
		{"-", false},              // stdin operand
		{"--", false},             // the terminator itself
	}
	for _, tc := range cases {
		if got := rgOptionConsumesNext(tc.word); got != tc.want {
			t.Errorf("rgOptionConsumesNext(%q) = %v, want %v", tc.word, got, tc.want)
		}
	}
	// Sanity: a name never sits in both long tables (that would be decided
	// by table order, not by ripgrep), and no negation is listed as
	// value-taking (rgOptionConsumesNext never reaches the value table for
	// a `--no-…` word).
	for name := range rgBoolLong {
		if rgValueLong[name] {
			t.Errorf("%q is in both long tables", name)
		}
	}
	for name := range rgValueLong {
		if strings.HasPrefix(name, "no-") {
			t.Errorf("negation %q listed as value-taking", name)
		}
	}
	// Sanity: every denied flag is a long, value-taking option (the scan
	// relies on the `flag` / `flag=value` spellings only).
	for _, flag := range rgExecFlags {
		if !strings.HasPrefix(flag, "--") || strings.Contains(flag, "=") {
			t.Errorf("denied flag %q is not a plain long option", flag)
		}
		if !rgValueLong[strings.TrimPrefix(flag, "--")] {
			t.Errorf("denied flag %q is not in the value table", flag)
		}
	}
}

// assertExecRODeniesNaming asserts the production path (ClassifyExecRO) denies
// args and that the notice names the offending flag and the remedy.
func assertExecRODeniesNaming(t *testing.T, repoRoot string, args []string, wantSubstr string) {
	t.Helper()
	got := ClassifyExecRO(args, repoRoot)
	if got.Allow {
		t.Fatalf("ClassifyExecRO(%q) ALLOWED; want deny", args)
	}
	if !strings.Contains(got.Notice, wantSubstr) {
		t.Errorf("ClassifyExecRO(%q) notice does not name %q: %q", args, wantSubstr, got.Notice)
	}
	if !strings.Contains(got.Notice, RgFlagLiteralRemedy) {
		t.Errorf("ClassifyExecRO(%q) notice does not name the remedy %q: %q", args, RgFlagLiteralRemedy, got.Notice)
	}
	assertDenyFooterLadder(t, got.Notice)
}

// TestClassifyExecRO_RgExecFlagForms is the form matrix of the rg rule on the
// path runExecRo takes (the REAL argv): both program-executing flags, attached
// and separated, in every position; a `--` an option consumes as its value is
// no terminator; after a real `--` the spelling is an operand. It only
// classifies — no command here is ever executed.
func TestClassifyExecRO_RgExecFlagForms(t *testing.T) {
	repoRoot := t.TempDir()
	positions := []struct {
		name string
		pre  []string // words before the flag
		post []string // words after the flag (or after its value)
	}{
		{"first", nil, []string{"pat", "."}},
		{"after a boolean short option", []string{"-n"}, []string{"pat", "docs/"}},
		{"after a boolean long option", []string{"--no-config"}, []string{"pat", "docs/"}},
		{"after the pattern", []string{"-n", "pat", "docs/"}, nil},
		{"after a path operand", []string{"docs/"}, []string{"pat"}},
	}
	for _, flag := range []string{"--pre", "--hostname-bin"} {
		flag := flag
		for _, pos := range positions {
			pos := pos
			t.Run("deny/"+flag[2:]+"/"+pos.name+"/attached", func(t *testing.T) {
				args := append([]string{"rg"}, pos.pre...)
				args = append(args, flag+"=./x.sh")
				args = append(args, pos.post...)
				assertExecRODeniesNaming(t, repoRoot, args, "'"+flag+"'")
			})
			t.Run("deny/"+flag[2:]+"/"+pos.name+"/separated", func(t *testing.T) {
				args := append([]string{"rg"}, pos.pre...)
				args = append(args, flag, "./x.sh")
				args = append(args, pos.post...)
				assertExecRODeniesNaming(t, repoRoot, args, "'"+flag+"'")
			})
		}
	}

	// Option-value consumption, terminator side: a `--` that ripgrep consumes
	// as the VALUE of the option before it ends nothing, so the flag after it
	// is still an option.
	consumedTerminator := []struct {
		name string
		args []string
	}{
		{"-e", []string{"rg", "-e", "--", "--pre=x", "pat"}},
		{"--regexp", []string{"rg", "--regexp", "--", "--pre=x", "pat"}},
		{"--maxdepth (alias)", []string{"rg", "--maxdepth", "--", "--pre=x", "f"}},
		{"-g", []string{"rg", "-g", "--", "--hostname-bin=./x.sh", "f"}},
		{"-f", []string{"rg", "-f", "--", "--pre", "./x.sh", "f"}},
		{"-ne (value letter last in the cluster)", []string{"rg", "-ne", "--", "--hostname-bin", "./x.sh", "f"}},
	}
	for _, tc := range consumedTerminator {
		tc := tc
		t.Run("deny/consumed terminator after "+tc.name, func(t *testing.T) {
			assertExecRODeniesNaming(t, repoRoot, tc.args, "rg flag")
		})
	}

	// Option-value consumption, conservative side. The denied spelling is
	// checked BEFORE the value-position step, so a flag-shaped PATTERN is
	// denied although ripgrep would read it as data. This is deliberate
	// (scanRgExecFlags): skipping a value position would make the deny depend
	// on the arity tables, and an unknown long option is read as value-taking.
	// Named here so that changing it is a conscious decision, never a drift.
	valuePosition := []struct {
		name string
		args []string
	}{
		{"flag-shaped pattern after -e", []string{"rg", "-e", "--pre=x", "pat"}},
		{"flag-shaped pattern after --regexp", []string{"rg", "--regexp", "--hostname-bin=./x.sh", "pat"}},
		{"separated flag-shaped pattern after -e", []string{"rg", "-e", "--pre", "./x.sh"}},
		{"flag-shaped pattern after an unknown long option", []string{"rg", "--some-new-flag", "--pre=x", "pat"}},
	}
	for _, tc := range valuePosition {
		tc := tc
		t.Run("deny/flag-shaped value/"+tc.name, func(t *testing.T) {
			got := ClassifyExecRO(tc.args, repoRoot)
			if got.Allow {
				t.Fatalf("ClassifyExecRO(%q) ALLOWED — the conservative value-position deny regressed; see scanRgExecFlags", tc.args)
			}
			if !strings.Contains(got.Notice, "rg flag") {
				t.Errorf("notice must name the rg flag rule: %q", got.Notice)
			}
		})
	}

	// Safe operands: after a real `--`, and words ripgrep reads as values.
	operands := []struct {
		name string
		args []string
	}{
		{"attached literal after the terminator", []string{"rg", "--", "--pre=x", "file"}},
		{"separated literal after the terminator", []string{"rg", "--", "--pre", "./x.sh", "file"}},
		{"hostname-bin literal after the terminator", []string{"rg", "--", "--hostname-bin=./x.sh", "file"}},
		{"literal after the pattern and a terminator", []string{"rg", "-n", "pat", "--", "--pre=x"}},
		{"literal after a no-value option and a terminator", []string{"rg", "-q", "--", "--pre", "./x.sh", "file"}},
		{"literal after a negation and a terminator", []string{"rg", "--no-pcre2", "--", "--hostname-bin", "./x.sh", "file"}},
		{"literal after an option's value and a terminator", []string{"rg", "-e", "pat", "--", "--pre=x"}},
		{"literal after a cluster-attached value and a terminator", []string{"rg", "-ne5", "--", "--pre=x", "pat"}},
		{"literal after a boolean long option and a terminator", []string{"rg", "--null", "--", "--pre=x", "file"}},
		// a long option with its value after `=` consumes nothing: the `--`
		// after it is a real terminator
		{"literal after an attached value and a terminator", []string{"rg", "--regexp=pat", "--", "--pre=x", "f"}},
		// an option-looking word read as a value is an operand: the `--`
		// after it is a real terminator
		{"option-looking word read as a value", []string{"rg", "-e", "-e", "--", "--pre=x", "f"}},
		{"consumed terminator and no flag", []string{"rg", "-e", "--", "-c", "README.agent.md"}},
		{"a quoted operand holding a terminator, no flag", []string{"rg", "-e", "x -- y", "pat"}},
		{"a flag-shaped fragment inside one operand", []string{"rg", "-e", "x --pre=y", "pat"}},
		{"an operand with a leading space is not an option", []string{"rg", " --pre=./x.sh", "pat"}},
		{"plain searches", []string{"rg", "-n", "pat", "docs/"}},
		{"--pre-glob is a filter, not --pre", []string{"rg", "--pre-glob", "*.sh", "pat", "."}},
		{"--no-pre is a negation, not --pre", []string{"rg", "--no-pre", "pat", "."}},
		{"--pre-glob=x is not --pre", []string{"rg", "--pre-glob=x", "pat", "."}},
		{"a path that merely contains the flag name", []string{"rg", "pat", "docs/--pre=x"}},
	}
	for _, tc := range operands {
		tc := tc
		t.Run("allow/"+tc.name, func(t *testing.T) {
			if got := ClassifyExecRO(tc.args, repoRoot); !got.Allow {
				t.Errorf("ClassifyExecRO(%q) denied — safe operand must ALLOW: %q", tc.args, got.Notice)
			}
		})
	}
}

// TestClassifyExecRO_QuotedOperandLoosening pins the three named exceptions
// of the switch to the REAL argv. Under exec-ro a flag-shaped fragment INSIDE
// ONE quoted operand is data (the receiving program cannot read it as an
// option); the same fragment as its own argument is still the flag.
func TestClassifyExecRO_QuotedOperandLoosening(t *testing.T) {
	repoRoot := t.TempDir()

	// ALLOWED: a flag-shaped fragment inside ONE operand.
	if got := ClassifyExecRO([]string{"git", "log", "--grep", "a --output=b"}, repoRoot); !got.Allow {
		t.Errorf("git log --grep \"a --output=b\" denied — a fragment inside ONE operand is data: %q", got.Notice)
	}
	// The string form re-splits the operand and denies it: the behaviour the
	// real argv replaces (it reads the fragment as a bare flag).
	if got := Classify(`git log --grep "a --output=b"`, repoRoot); got.Allow {
		t.Errorf("string form unexpectedly allows the re-split command; the loosening note would be inaccurate")
	}

	// STILL DENIED: the flag as its own argument, attached value included.
	deny := []struct {
		name string
		args []string
	}{
		{"git diff --output=tmp/out.txt", []string{"git", "diff", "--output=tmp/out.txt"}},
		{"git log --grep=x --output=f", []string{"git", "log", "--grep=x", "--output=f"}},
		{"git log --grep x --output=f (separated grep value)", []string{"git", "log", "--grep", "x", "--output=f"}},
		{"git log --output f (separated output value)", []string{"git", "log", "--output", "f"}},
		{"git diff --ext-diff", []string{"git", "diff", "--ext-diff"}},
		{"git grep -Opager (stuck short form)", []string{"git", "grep", "-Opager", "pat"}},
		{"find . -delete", []string{"find", ".", "-delete"}},
		{"sort -oout (value attached)", []string{"sort", "-oout", "in"}},
		{"sed -n --sandbox -i f", []string{"sed", "-n", "--sandbox", "-i", "f"}},
		{"rg --pre=./x.sh pat .", []string{"rg", "--pre=./x.sh", "pat", "."}},
		{"rg -e 'x -- y' --pre=./x.sh f (the flag is still its own argument)", []string{"rg", "-e", "x -- y", "--pre=./x.sh", "f"}},
		// The same payload behind a launcher or a path-spelled binary never
		// reaches the flag scan: the leading binary is not in the read-only
		// set, so exec-ro denies by default.
		{"env rg --pre=x . (default-deny: env is not a read-only binary)", []string{"env", "rg", "--pre=x", "."}},
		{"./rg --pre=x . (default-deny: a path-spelled binary is not in the set)", []string{"./rg", "--pre=x", "."}},
		{"RIPGREP_CONFIG_PATH=x rg -n pat (default-deny: an env assignment is not a binary)", []string{"RIPGREP_CONFIG_PATH=x", "rg", "-n", "pat"}},
	}
	for _, tc := range deny {
		tc := tc
		t.Run("deny/"+tc.name, func(t *testing.T) {
			got := ClassifyExecRO(tc.args, repoRoot)
			if got.Allow {
				t.Fatalf("ClassifyExecRO(%q) ALLOWED; want deny", tc.args)
			}
			if got.Notice == "" {
				t.Fatalf("ClassifyExecRO(%q) denied with EMPTY notice", tc.args)
			}
		})
	}
}

// TestClassifyExecRO_QuotedOptionGuard pins the limit of that loosening: it
// covers OPERANDS, and the value a long option carries after `=`. Other
// option text that carries whitespace is read by the receiving program as
// options, differently per tool (`sort "-ro out" in` is -r, then -o with the
// file name " out"; `sort "-ro --output"` writes a file named " --output"), so
// exec-ro denies it rather than classify it under a whole-argument flag rule.
// The write/exec flags of the `--name=value` shape are still denied by their
// own rules.
func TestClassifyExecRO_QuotedOptionGuard(t *testing.T) {
	repoRoot := t.TempDir()

	deny := []struct {
		name string
		args []string
	}{
		// GNU sort reads this ONE argument as -r, then -o with the attached
		// file name " --output": a write the whole-argument rule cannot see.
		{`sort "-ro --output"`, []string{"sort", "-ro --output"}},
		{`sort "-ro out" in`, []string{"sort", "-ro out", "in"}},
		{`sort "-nro out" in`, []string{"sort", "-nro out", "in"}},
		{`sort "-k 2" f`, []string{"sort", "-k 2", "f"}},
		{`rg "-e a b" pat`, []string{"rg", "-e a b", "pat"}},
		{`rg -- "-e x" (after the terminator; denied alike)`, []string{"rg", "--", "-e x"}},
		{`git log "--grep a --output=b"`, []string{"git", "log", "--grep a --output=b"}},
		{`git diff "--output x"`, []string{"git", "diff", "--output x"}},
		{`find . "-name -delete"`, []string{"find", ".", "-name -delete"}},
		{`sed -n --sandbox "-e p" f`, []string{"sed", "-n", "--sandbox", "-e p", "f"}},
		{`tab inside: sort "-k<TAB>2" f`, []string{"sort", "-k\t2", "f"}},
		// An abbreviation of a denied long flag, with its value attached. Some
		// tools accept an unambiguous abbreviation (GNU sort does — `--o=` is
		// `--output=`; so does `git grep` — `--open=` is
		// `--open-files-in-pager=`), so this is option text, not data. The
		// guard denies the spelling for every tool alike, including those
		// that would reject it themselves (ripgrep and git's top-level
		// options match long names exactly).
		{`git grep "--open=x y" pat (--open abbreviates --open-files-in-pager)`, []string{"git", "grep", "--open=x y", "pat"}},
		{`git grep "--open=x y --output=f" pat`, []string{"git", "grep", "--open=x y --output=f", "pat"}},
		{`sort "--o=out file" in (--o abbreviates --output)`, []string{"sort", "--o=out file", "in"}},
		{`rg "--pr=x y" pat (unknown option text; ripgrep matches exactly)`, []string{"rg", "--pr=x y", "pat"}},
		{`sed -n --sandbox "--in-plac=.bak x" f (--in-plac abbreviates --in-place)`, []string{"sed", "-n", "--sandbox", "--in-plac=.bak x", "f"}},
		// A git GLOBAL flag abbreviated before the verb, with whitespace in
		// the attached value: the walker consumes an unknown `--x=y`
		// argument without classifying it, so the guard denies the
		// abbreviation of every git global flag — denied, path-classified, or
		// value-bearing (the spaced form keeps the registry's own verdict).
		{`git "--git-d=/external x" log`, []string{"git", "--git-d=/external x", "log"}},
		{`git "--exec-p=/x y" log`, []string{"git", "--exec-p=/x y", "log"}},
		{`git "--work-tre=x y" log`, []string{"git", "--work-tre=x y", "log"}},
		{`git "--namespac=a b" log`, []string{"git", "--namespac=a b", "log"}},
		// The same with the flag's full name: the attached value is one
		// argument, the spaced form is the allowed data shape.
		{`git "--namespace=a b" log`, []string{"git", "--namespace=a b", "log"}},
		// The flag name before the verb: the write-flag scan reads only the
		// arguments after the verb, and git itself rejects an unknown option
		// there; the guard does not rely on that.
		{`git "--output=b f" log`, []string{"git", "--output=b f", "log"}},
	}
	for _, tc := range deny {
		tc := tc
		t.Run("deny/"+tc.name, func(t *testing.T) {
			got := ClassifyExecRO(tc.args, repoRoot)
			if got.Allow {
				t.Fatalf("ClassifyExecRO(%q) ALLOWED; want deny (quoted option)", tc.args)
			}
			if !strings.Contains(got.Notice, "is option text that contains whitespace") {
				t.Fatalf("ClassifyExecRO(%q) denied for another reason; want the quoted-option notice: %q", tc.args, got.Notice)
			}
			assertDenyFooterLadder(t, got.Notice)
		})
	}

	// The notice names the offending argument and its position, and the two
	// ways to pass data with whitespace. It carries no `--` remedy: the guard
	// denies option text before and after a terminator alike.
	got := ClassifyExecRO([]string{"sort", "-n", "-ro out", "in"}, repoRoot)
	for _, want := range []string{"argument 2", `"-ro out"`, "separate arguments", "with `=`"} {
		if !strings.Contains(got.Notice, want) {
			t.Errorf("quoted-option notice lacks %q: %q", want, got.Notice)
		}
	}
	if strings.Contains(got.Notice, "after `--`") {
		t.Errorf("quoted-option notice offers the rg `--` remedy, which this deny cannot use: %q", got.Notice)
	}
	// A long argument is shortened, not dumped.
	got = ClassifyExecRO([]string{"sort", "-" + strings.Repeat("k", 300) + " x"}, repoRoot)
	if strings.Contains(got.Notice, strings.Repeat("k", 100)) || !strings.Contains(got.Notice, "…") {
		t.Errorf("quoted-option notice does not shorten a long argument: %.120q", got.Notice)
	}

	// A write/exec flag of the `--name=value` shape keeps its own rule's
	// notice: the guard passes the value through as data, the flag rule does
	// not pass the flag.
	flagDeny := []struct {
		name, want string
		args       []string
	}{
		{"git diff --output=x y", "git subcommand flag", []string{"git", "diff", "--output=x y"}},
		{"git grep --open-files-in-pager=x y", "git subcommand flag", []string{"git", "grep", "--open-files-in-pager=x y", "pat"}},
		{"sort --output=out file", "sort flag '--output'", []string{"sort", "--output=out file", "in"}},
		{"rg --pre=./x y", "rg flag '--pre'", []string{"rg", "--pre=./x y", "pat"}},
		{"rg --hostname-bin=./x y", "rg flag '--hostname-bin'", []string{"rg", "--hostname-bin=./x y", "pat"}},
		{"sed -n --sandbox --in-place=.bak x", "sed flag '-i'", []string{"sed", "-n", "--sandbox", "--in-place=.bak x", "f"}},
		{"git grep -Opager x", "git subcommand flag", []string{"git", "grep", "-Opager x", "pat"}},
		// A config/exec global keeps the registry's own notice.
		{"git --config-env=x y log", "git global flag '--config-env'", []string{"git", "--config-env=x y", "log"}},
		{"git -c \"x y\" log", "git global flag '-c'", []string{"git", "-c", "x y", "log"}},
		{`rg "-e x -- y" --pre=./x.sh f (a quoted option ahead of the real flag)`, "rg flag '--pre'", []string{"rg", "-e x -- y", "--pre=./x.sh", "f"}},
		// A short cluster is never passed through, with or without a `=`.
		{`sort "-k=2 3"`, "is option text", []string{"sort", "-k=2 3", "f"}},
		{`sort "-- x=y"`, "is option text", []string{"sort", "-- x=y"}},
		{`sort "--=x y"`, "is option text", []string{"sort", "--=x y"}},
	}
	for _, tc := range flagDeny {
		got := ClassifyExecRO(tc.args, repoRoot)
		if got.Allow || !strings.Contains(got.Notice, tc.want) {
			t.Errorf("ClassifyExecRO(%q) = %v; want deny naming %q: %q", tc.args, got.Allow, tc.want, got.Notice)
		}
	}

	// ALLOWED: whitespace inside an OPERAND (no leading dash) or inside the
	// value a long option carries after `=` is data.
	allow := []struct {
		name string
		args []string
	}{
		{`sort "a -o b"`, []string{"sort", "a -o b"}},
		{`sort "in file" "out file"`, []string{"sort", "in file", "out file"}},
		{`sort -- " -o out" (leading space: an operand)`, []string{"sort", "--", " -o out"}},
		{`git log --grep "x --output=y" -n`, []string{"git", "log", "--grep", "x --output=y", "-n"}},
		{`rg "pat tern" .`, []string{"rg", "pat tern", "."}},
		{`rg -e "x -- y" .`, []string{"rg", "-e", "x -- y", "."}},
		{`rg -`, []string{"rg", "-"}},
		// What the shell hands the program for `--format="%H %s"`, for
		// `--since="2 days ago"`, for `--grep="a --output=b"`.
		{`git log --format="%H %s"`, []string{"git", "log", "--format=%H %s"}},
		{`git log --since="2 days ago"`, []string{"git", "log", "--since=2 days ago"}},
		{`git log --grep="a --output=b"`, []string{"git", "log", "--grep=a --output=b"}},
		{`rg --replace="a b" pat`, []string{"rg", "--replace=a b", "pat"}},
		{`find . -name "*.go x"`, []string{"find", ".", "-name", "*.go x"}},
		{`git diff "--src-prefix=x y"`, []string{"git", "diff", "--src-prefix=x y"}},
		{`git log "--pretty=format:%h x"`, []string{"git", "log", "--pretty=format:%h x"}},
		{`git log "--max-count=3 x"`, []string{"git", "log", "--max-count=3 x"}},
		{`git diff -n 1 (an option without whitespace is not the guard's business)`, []string{"git", "diff", "-n", "1"}},
	}
	for _, tc := range allow {
		tc := tc
		t.Run("allow/"+tc.name, func(t *testing.T) {
			if got := ClassifyExecRO(tc.args, repoRoot); !got.Allow {
				t.Errorf("ClassifyExecRO(%q) denied — whitespace inside an OPERAND is data: %q", tc.args, got.Notice)
			}
		})
	}
}

// TestClassifyExecRO_OptionGuardWhitespaceClasses pins the whitespace set the
// quoted-option guard reads: every character the string form split on
// (strings.Fields, i.e. unicode.IsSpace), not only the space and the tab. The
// metacharacter gate denies a newline and lets a carriage return, a vertical
// tab, a form feed, a next line and the Unicode spaces through, and an option
// parser reads `sort "-ro\r--output"` exactly like the space spelling: -r,
// then -o with a file name. For each class the sort row and the git row were
// a DENY under the string form (the re-split exposed the flag), which the
// first loop re-asserts, so the real argv must not turn them into an allow.
func TestClassifyExecRO_OptionGuardWhitespaceClasses(t *testing.T) {
	repoRoot := t.TempDir()

	classes := []struct {
		name string
		sep  string
	}{
		{"space", " "},
		{"tab", "\t"},
		{"carriage return", "\r"},
		{"vertical tab", "\v"},
		{"form feed", "\f"},
		{"next line", "\u0085"},
		{"no-break space", "\u00a0"},
		{"ogham space mark", "\u1680"},
		{"ideographic space", "\u3000"},
	}
	// Every class is whitespace to the guard's predicate.
	for _, c := range classes {
		if !hasUnicodeSpace("a"+c.sep+"b") || !unicode.IsSpace([]rune(c.sep)[0]) {
			t.Errorf("class %q: fixture is not whitespace", c.name)
		}
	}
	// …and the characters the string form split on are exactly these.
	for _, r := range " \t\n\v\f\r\u0085\u00a0" {
		if fields := strings.Fields("a" + string(r) + "b"); len(fields) != 2 {
			t.Errorf("strings.Fields does not split on %q; the guard's set claim would be wrong", r)
		}
	}
	// A newline and a carriage return are the two the metacharacter gate
	// treats differently; both must end in a deny either way.
	for _, c := range classes {
		c := c
		t.Run("sort/"+c.name, func(t *testing.T) {
			args := []string{"sort", "-ro" + c.sep + "--output", "in"}
			// The string form denied it: the re-split exposed `--output`.
			if got := Classify(strings.Join(args, " "), repoRoot); got.Allow {
				t.Fatalf("Classify(%q) allows; the row is not a string-form deny", strings.Join(args, " "))
			}
			got := ClassifyExecRO(args, repoRoot)
			if got.Allow || !strings.Contains(got.Notice, "is option text that contains whitespace") {
				t.Fatalf("ClassifyExecRO(%q) = %v; want the quoted-option deny: %q", args, got.Allow, got.Notice)
			}
		})
		t.Run("git/"+c.name, func(t *testing.T) {
			args := []string{"git", "diff", "-O" + c.sep + "x"}
			if got := Classify(strings.Join(args, " "), repoRoot); got.Allow {
				t.Fatalf("Classify(%q) allows; the row is not a string-form deny", strings.Join(args, " "))
			}
			got := ClassifyExecRO(args, repoRoot)
			if got.Allow || !strings.Contains(got.Notice, "is option text that contains whitespace") {
				t.Fatalf("ClassifyExecRO(%q) = %v; want the quoted-option deny: %q", args, got.Allow, got.Notice)
			}
		})
	}

	// The same option text behind other tools, for every class at once: the
	// guard reads the argument, not the tool.
	for _, c := range classes {
		rows := []struct {
			name string
			args []string
		}{
			{`sort "-n<sep>-o" in`, []string{"sort", "-n" + c.sep + "-o", "in"}},
			{`rg "-e<sep>a b" pat`, []string{"rg", "-e" + c.sep + "a b", "pat"}},
			{`find . "-name<sep>-delete"`, []string{"find", ".", "-name" + c.sep + "-delete"}},
			{`sed -n --sandbox "-e<sep>p" f`, []string{"sed", "-n", "--sandbox", "-e" + c.sep + "p", "f"}},
			{`git log "--grep<sep>a --output=b"`, []string{"git", "log", "--grep" + c.sep + "a --output=b"}},
		}
		for _, row := range rows {
			row := row
			t.Run(c.name+"/"+row.name, func(t *testing.T) {
				got := ClassifyExecRO(row.args, repoRoot)
				if got.Allow || !strings.Contains(got.Notice, "is option text that contains whitespace") {
					t.Fatalf("ClassifyExecRO(%q) = %v; want the quoted-option deny: %q", row.args, got.Allow, got.Notice)
				}
			})
		}
	}

	// A whitespace-bearing value the tools read as data stays allowed, for
	// every class: the guard reads the shape, not the character.
	for _, c := range classes {
		rows := []struct {
			name string
			args []string
		}{
			{`sort "a<sep>-o b" (operand)`, []string{"sort", "a" + c.sep + "-o b"}},
			{`git log --format="%H<sep>%s" (value after =)`, []string{"git", "log", "--format=%H" + c.sep + "%s"}},
		}
		for _, row := range rows {
			row := row
			t.Run("allow/"+c.name+"/"+row.name, func(t *testing.T) {
				if got := ClassifyExecRO(row.args, repoRoot); !got.Allow {
					t.Fatalf("ClassifyExecRO(%q) denied — the whitespace is inside data: %q", row.args, got.Notice)
				}
			})
		}
	}
}

// TestClassifyExecRO_SeparatedGlobalValue pins the second declared shape of
// the switch to the REAL argv: the value an option takes as the NEXT argument.
// `git -C "<repo>/a commit" log` hands git ONE directory name; the string form
// re-split it and read `commit` as the verb. The whitespace is all that
// changes — the walker still classifies the path against the repo, still
// reads the verb after the value, and the config/exec globals still deny.
func TestClassifyExecRO_SeparatedGlobalValue(t *testing.T) {
	repoRoot := t.TempDir()
	inRepo := filepath.Join(repoRoot, "a commit")
	outRepo := filepath.Join(filepath.Dir(repoRoot), "out side")

	allow := []struct {
		name string
		args []string
	}{
		{`git -C "<repo>/a commit" log`, []string{"git", "-C", inRepo, "log"}},
		{`git -C "<repo>/a commit" status`, []string{"git", "-C", inRepo, "status"}},
		{`git --git-dir "<repo>/a b" status`, []string{"git", "--git-dir", filepath.Join(repoRoot, "a b"), "status"}},
		{`git --work-tree "<repo>/a b" status`, []string{"git", "--work-tree", filepath.Join(repoRoot, "a b"), "status"}},
		{`git --namespace "a b" log`, []string{"git", "--namespace", "a b", "log"}},
	}
	for _, tc := range allow {
		tc := tc
		t.Run("allow/"+tc.name, func(t *testing.T) {
			if got := ClassifyExecRO(tc.args, repoRoot); !got.Allow {
				t.Fatalf("ClassifyExecRO(%q) denied: %q", tc.args, got.Notice)
			}
			// Unchanged against the argv form HEAD already had.
			if got := ClassifyArgs(tc.args[0], tc.args[1:], repoRoot); !got.Allow {
				t.Fatalf("ClassifyArgs(%q) denied — the shape predates this change: %q", tc.args, got.Notice)
			}
		})
	}

	deny := []struct {
		name string
		args []string
	}{
		{`git -C "<repo>/../out side" log (outside the repo)`, []string{"git", "-C", outRepo, "log"}},
		{`git -C "rela tive" log (a relative path)`, []string{"git", "-C", "rela tive", "log"}},
		{`git --git-dir "<repo>/../out side" status`, []string{"git", "--git-dir", outRepo, "status"}},
		{`git --work-tree "<repo>/../out side" status`, []string{"git", "--work-tree", outRepo, "status"}},
		{`git -c "core.x y" log (config global)`, []string{"git", "-c", "core.x y", "log"}},
		{`git --config-env "core.x y" log`, []string{"git", "--config-env", "core.x y", "log"}},
		{`git --exec-path "<repo>/x y" log`, []string{"git", "--exec-path", filepath.Join(repoRoot, "x y"), "log"}},
		// The verb is still read after the value, and the verb's own flag
		// rules still run.
		{`git -C "<repo>/a commit" commit`, []string{"git", "-C", inRepo, "commit"}},
		{`git -C "<repo>/a commit" push`, []string{"git", "-C", inRepo, "push"}},
		{`git -C "<repo>/a commit" log --output=f`, []string{"git", "-C", inRepo, "log", "--output=f"}},
		// A value that is itself option text is not a path the walker passes.
		{`git -C "-o x" log (option text as the value)`, []string{"git", "-C", "-o x", "log"}},
	}
	for _, tc := range deny {
		tc := tc
		t.Run("deny/"+tc.name, func(t *testing.T) {
			got := ClassifyExecRO(tc.args, repoRoot)
			if got.Allow || got.Notice == "" {
				t.Fatalf("ClassifyExecRO(%q) = %v; want deny with a notice: %q", tc.args, got.Allow, got.Notice)
			}
			if got := ClassifyArgs(tc.args[0], tc.args[1:], repoRoot); got.Allow {
				t.Fatalf("ClassifyArgs(%q) ALLOWED; the deny must hold on both argv entry points", tc.args)
			}
		})
	}

	// What the string form made of the loosened row: `commit` as the verb.
	if got := Classify("git -C "+inRepo+" log", repoRoot); got.Allow {
		t.Fatalf("Classify(%q) allows; the row does not contrast with the string form", "git -C "+inRepo+" log")
	}
}

// TestClassifyExecRO_ResidualForms CHARACTERISES forms the flag rules do not
// match today. They are listed as residuals under "Flag rules for read tools"
// in docs/ai/shell-execution.md, and none of them is new: the string form
// allowed each as well (asserted per row). A change that closes one flips its
// row from ALLOW to DENY here DELIBERATELY, together with the doc — do not
// add a row to keep a gap testable.
func TestClassifyExecRO_ResidualForms(t *testing.T) {
	repoRoot := t.TempDir()

	residuals := []struct {
		name string
		args []string
	}{
		{"sort -ro out in (a short cluster)", []string{"sort", "-ro", "out", "in"}},
		{"sort -nro out in (a short cluster)", []string{"sort", "-nro", "out", "in"}},
		{"sort --o=out in (an abbreviation of --output)", []string{"sort", "--o=out", "in"}},
		{"sort --compress-program=prog in (runs a program)", []string{"sort", "--compress-program=prog", "in"}},
		// The same --name=value residual with whitespace in its value: the name
		// abbreviates no denied flag, so the option-text guard treats the value
		// as data (the doc says so; step 2a and later decide the rule).
		{"sort --compress-program=./p x in, value in ONE argument (data by the guard's rule)", []string{"sort", "--compress-program=./p x", "in"}},
		{"sort --temporary-directory=./d x in, value in ONE argument (data by the guard's rule)", []string{"sort", "--temporary-directory=./d x", "in"}},
		{"sort -T /elsewhere in (a temporary directory)", []string{"sort", "-T", "/elsewhere", "in"}},
		{"sed -n --sandbox -ni p f (a short cluster containing i)", []string{"sed", "-n", "--sandbox", "-ni", "p", "f"}},
		{"git grep --open=x pat (an abbreviation of a denied flag)", []string{"git", "grep", "--open=x", "pat"}},
	}
	for _, tc := range residuals {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyExecRO(tc.args, repoRoot)
			if !got.Allow {
				t.Errorf("ClassifyExecRO(%q) is no longer a residual: %q\n drop the row and the doc entry together", tc.args, got.Notice)
			}
			// Both entry paths agree: the exec-sandbox fallback calls the argv
			// form, which shares the flag rules and the option-text guard.
			if argsv := ClassifyArgs(tc.args[0], tc.args[1:], repoRoot); argsv.Allow != got.Allow {
				t.Errorf("ClassifyArgs(%q) = %v but ClassifyExecRO = %v (%q)", tc.args, argsv.Allow, got.Allow, argsv.Notice)
			}
			// The gap predates the real-argv switch.
			if want := Classify(strings.Join(tc.args, " "), repoRoot); want.Allow != got.Allow {
				t.Errorf("the string form and the real argv disagree on %q: string=%v argv=%v", tc.args, want.Allow, got.Allow)
			}
		})
	}
}
