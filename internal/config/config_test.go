package config

import (
	"testing"
	"time"

	"devdoctor/internal/check"
)

func TestProfiles(t *testing.T) {
	quick, err := Build(ProfileQuick, 0, 0, 0, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if quick.Profile != ProfileQuick || !quick.Quick || quick.Full {
		t.Fatalf("quick flags wrong: %+v", quick)
	}
	if quick.ShellTiming {
		t.Fatal("quick profile must disable shell timing")
	}
	if quick.MaxSecretFiles >= 250 || quick.MaxProjects >= 40 {
		t.Fatalf("quick profile should be shallower: files=%d projects=%d", quick.MaxSecretFiles, quick.MaxProjects)
	}

	standard, err := Build(ProfileStandard, 0, 0, 0, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if standard.Profile != ProfileStandard || standard.Quick || standard.Full {
		t.Fatalf("standard flags wrong: %+v", standard)
	}
	if !standard.ShellTiming {
		t.Fatal("standard profile must enable shell timing")
	}
	if standard.MaxSecretFiles != 250 || standard.MaxProjects != 40 || standard.Timeout != 5*time.Second {
		t.Fatalf("standard defaults wrong: %+v", standard)
	}

	full, err := Build(ProfileFull, 0, 0, 0, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if full.Profile != ProfileFull || full.Quick || !full.Full {
		t.Fatalf("full flags wrong: %+v", full)
	}
	if !full.ShellTiming {
		t.Fatal("full profile must enable shell timing")
	}
	if full.MaxSecretFiles <= standard.MaxSecretFiles || full.MaxProjects <= standard.MaxProjects || full.Timeout <= standard.Timeout {
		t.Fatalf("full profile should be deeper than standard: %+v", full)
	}

	empty, err := Build("", 0, 0, 0, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if empty.Profile != ProfileStandard {
		t.Fatalf("empty profile resolved to %q, want standard", empty.Profile)
	}

	if _, err := Build("turbo", 0, 0, 0, nil, false); err == nil {
		t.Fatal("expected an error for an unknown profile")
	}
}

func TestOverridesAndValidation(t *testing.T) {
	roots := []string{"~/Projects", "~/src"}
	opts, err := Build(ProfileStandard, 2*time.Second, 42, 7, roots, true)
	if err != nil {
		t.Fatal(err)
	}
	if opts.Timeout != 2*time.Second || opts.MaxSecretFiles != 42 || opts.MaxProjects != 7 {
		t.Fatalf("overrides not applied: %+v", opts)
	}
	if len(opts.Roots) != 2 || !opts.NoProjects {
		t.Fatalf("roots/no-projects not applied: %+v", opts)
	}
	if opts.Profile != ProfileStandard {
		t.Fatalf("profile changed by overrides: %q", opts.Profile)
	}

	// A quick profile with an explicit timeout keeps the quick depth.
	opts, err = Build(ProfileQuick, 9*time.Second, 0, 0, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if opts.Timeout != 9*time.Second || opts.Quick != true || opts.ShellTiming {
		t.Fatalf("quick override wrong: %+v", opts)
	}

	bad := []struct {
		name        string
		timeout     time.Duration
		maxFiles    int
		maxProjects int
	}{
		{"timeout too small", 100 * time.Millisecond, 0, 0},
		{"timeout too large", 61 * time.Second, 0, 0},
		{"max files too small", 0, 5, 0},
		{"max files too large", 0, 9000, 0},
		{"max projects too large", 0, 0, 1001},
	}
	for _, c := range bad {
		if _, err := Build(ProfileStandard, c.timeout, c.maxFiles, c.maxProjects, nil, false); err == nil {
			t.Errorf("%s: expected an error", c.name)
		}
	}
}

func TestBuildOptionsType(t *testing.T) {
	opts, err := Build(ProfileFull, 0, 0, 0, []string{"."}, false)
	if err != nil {
		t.Fatal(err)
	}
	var _ check.Options = opts
	if !opts.Full || opts.Timeout < 5*time.Second {
		t.Fatalf("unexpected full options: %+v", opts)
	}
}
