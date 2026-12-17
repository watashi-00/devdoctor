package check

import (
	"strings"
	"testing"
)

func TestDefinitionWeightsSumTo100(t *testing.T) {
	if len(Definitions) != 7 {
		t.Fatalf("expected 7 checks, got %d", len(Definitions))
	}
	seen := map[string]bool{}
	sum := 0.0
	for _, d := range Definitions {
		if d.ID == "" || d.Title == "" || d.Category == "" || d.Detail == "" {
			t.Fatalf("incomplete definition: %+v", d)
		}
		if seen[d.ID] {
			t.Fatalf("duplicate check id %q", d.ID)
		}
		seen[d.ID] = true
		if d.Weight < 0 {
			t.Fatalf("%s has negative weight %v", d.ID, d.Weight)
		}
		sum += d.Weight
	}
	if sum != 100 {
		t.Fatalf("weights sum to %v, want 100", sum)
	}
	if got := Definition(CheckSecrets).Title; got != "Exposed secrets" {
		t.Fatalf("Definition(%q).Title = %q", CheckSecrets, got)
	}
	if got := Definition("missing"); got.ID != "missing" {
		t.Fatalf("unknown definition = %+v", got)
	}
}

func TestGradeBoundaries(t *testing.T) {
	cases := []struct {
		score float64
		want  string
	}{
		{100, "A+"}, {95, "A+"}, {94.9, "A"}, {90, "A"}, {89.9, "A-"},
		{85, "A-"}, {80, "B+"}, {75, "B"}, {70, "B-"}, {65, "C+"},
		{60, "C"}, {50, "D"}, {49.9, "F"}, {0, "F"},
	}
	for _, c := range cases {
		if got := Grade(c.score); got != c.want {
			t.Errorf("Grade(%v) = %q, want %q", c.score, got, c.want)
		}
	}
}

func TestApplyFindings(t *testing.T) {
	res := Result{}
	applyFindings(&res)
	if res.Status != StatusPass || res.Score != 100 {
		t.Fatalf("clean result: status=%s score=%v", res.Status, res.Score)
	}

	res = Result{Issues: []Issue{{Severity: StatusWarn}}}
	applyFindings(&res)
	if res.Status != StatusWarn || res.Score != 90 {
		t.Fatalf("one warning: status=%s score=%v", res.Status, res.Score)
	}

	res = Result{Issues: []Issue{{Severity: StatusWarn}, {Severity: StatusWarn}, {Severity: StatusWarn}, {Severity: StatusWarn}}}
	applyFindings(&res)
	if res.Status != StatusFail || res.Score != 60 {
		t.Fatalf("four warnings: status=%s score=%v", res.Status, res.Score)
	}

	res = Result{Issues: []Issue{{Severity: StatusFail}, {Severity: StatusWarn}}}
	applyFindings(&res)
	if res.Status != StatusFail || res.Score != 60 {
		t.Fatalf("fail+warn: status=%s score=%v", res.Status, res.Score)
	}
}

func TestVerdictMentionsFailure(t *testing.T) {
	cases := []struct {
		score      float64
		warn, fail int
		contains   string
	}{
		{92, 0, 0, "healthy"},
		{92, 1, 0, "minor findings"},
		{84, 0, 1, "at least one check failed"},
		{30, 0, 2, "failing essential checks"},
	}
	for _, c := range cases {
		got := verdict(c.score, c.warn, c.fail)
		if got == "" {
			t.Errorf("empty verdict for %+v", c)
			continue
		}
		if !strings.Contains(strings.ToLower(got), strings.ToLower(c.contains)) {
			t.Errorf("verdict(%v,%d,%d) = %q, want mention of %q", c.score, c.warn, c.fail, got, c.contains)
		}
	}
}
