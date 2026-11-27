package schema

import (
	"strings"
	"testing"
)

// The `review_roster` profile block is the per-repo activation switch of the
// reviewer-roster compiler. These tests pin the three properties every profile
// that never carries the block relies on: absent stays absent, an invalid block
// is a Validate error (never a silent reconcile fix), and a project selection
// survives a reconcile unchanged (project-wins).

func TestHarnessProfileValidate_ReviewRosterModes(t *testing.T) {
	for _, mode := range []string{"disabled", "inherit", "repo-only"} {
		raw := []byte("profile: coordination\nreview_roster:\n  mode: " + mode + "\n")
		if errs := (HarnessProfile{}).Validate(raw); len(errs) != 0 {
			t.Fatalf("mode %q: expected no errors, got: %+v", mode, errs)
		}
		d := mustParseProfile(t, raw)
		if d.ReviewRoster == nil || d.ReviewRoster.Mode != mode {
			t.Fatalf("mode %q: expected the block to round-trip, got %+v", mode, d.ReviewRoster)
		}
	}
}

func TestHarnessProfileValidate_ReviewRosterRejects(t *testing.T) {
	cases := []struct {
		name  string
		raw   string
		field string
	}{
		{"bad enum", "review_roster: {mode: sometimes}\n", "review_roster.mode"},
		{"non-string mode", "review_roster: {mode: 3}\n", "review_roster.mode"},
		{"missing mode", "review_roster: {}\n", "review_roster"},
		{"unknown key", "review_roster: {mode: inherit, count: 3}\n", "review_roster.count"},
		{"not a mapping", "review_roster: inherit\n", "review_roster"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := (HarnessProfile{}).Validate([]byte(tc.raw))
			found := false
			for _, e := range errs {
				if e.Field == tc.field {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected an error on %q, got: %+v", tc.field, errs)
			}
		})
	}
}

func TestHarnessProfileValidate_ReviewRosterNilIsAbsent(t *testing.T) {
	// `review_roster:` with nothing under it is an empty selection, not an error.
	raw := []byte("profile: minimal\nreview_roster:\n")
	if errs := (HarnessProfile{}).Validate(raw); len(errs) != 0 {
		t.Fatalf("expected no errors, got: %+v", errs)
	}
	if d := mustParseProfile(t, raw); d.ReviewRoster != nil {
		t.Fatalf("expected the nil block to decode as absent, got %+v", d.ReviewRoster)
	}
}

func TestHarnessProfileReconcile_ReviewRosterAbsentStaysAbsent(t *testing.T) {
	// Every profile that never carried the block must marshal byte-identically:
	// a non-noop reconcile must not invent `review_roster:`.
	res, err := (HarnessProfile{}).Reconcile([]byte("profile: coordination\n"), []byte("profile: minimal\n"))
	if err != nil {
		t.Fatalf("reconcile errored: %v", err)
	}
	if res.Outcome != OutcomeApply {
		t.Fatalf("expected Apply, got %s", res.Outcome)
	}
	if strings.Contains(string(res.Merged), "review_roster") {
		t.Fatalf("merged output must not contain review_roster; got:\n%s", res.Merged)
	}
}

func TestHarnessProfileReconcile_ReviewRosterProjectWins(t *testing.T) {
	project := []byte("profile: coordination\nreview_roster:\n  mode: repo-only\n")
	platformDefault := []byte("profile: minimal\nreview_roster:\n  mode: inherit\n")
	res, err := (HarnessProfile{}).Reconcile(project, platformDefault)
	if err != nil {
		t.Fatalf("reconcile errored: %v", err)
	}
	d := mustParseProfile(t, res.Merged)
	if d.ReviewRoster == nil || d.ReviewRoster.Mode != "repo-only" {
		t.Fatalf("expected the project mode to win, got %+v", d.ReviewRoster)
	}
}

func TestHarnessProfileReconcile_ReviewRosterSeededFromPlatform(t *testing.T) {
	// When only the platform default carries the block, it is seeded.
	res, err := (HarnessProfile{}).Reconcile([]byte("profile: coordination\n"), []byte("profile: minimal\nreview_roster:\n  mode: inherit\n"))
	if err != nil {
		t.Fatalf("reconcile errored: %v", err)
	}
	d := mustParseProfile(t, res.Merged)
	if d.ReviewRoster == nil || d.ReviewRoster.Mode != "inherit" {
		t.Fatalf("expected the platform mode to be seeded, got %+v", d.ReviewRoster)
	}
}
