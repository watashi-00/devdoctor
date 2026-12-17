// Package config resolves CLI flags into check options.
package config

import (
	"fmt"
	"time"

	"devdoctor/internal/check"
)

// Profiles tune the depth of a run.
const (
	ProfileQuick    = "quick"
	ProfileStandard = "standard"
	ProfileFull     = "full"
)

// Build returns check options for a profile with optional overrides.
func Build(profile string, timeout time.Duration, maxFiles, maxProjects int, roots []string, noProjects bool) (check.Options, error) {
	opts := check.Options{
		Profile:        ProfileStandard,
		Timeout:        5 * time.Second,
		MaxSecretFiles: 250,
		MaxProjects:    40,
		ShellTiming:    true,
		Roots:          roots,
		NoProjects:     noProjects,
	}

	switch profile {
	case ProfileQuick, "fast":
		opts.Profile = ProfileQuick
		opts.Quick = true
		opts.Timeout = 3 * time.Second
		opts.MaxSecretFiles = 90
		opts.MaxProjects = 15
		opts.ShellTiming = false
	case ProfileFull:
		opts.Profile = ProfileFull
		opts.Full = true
		opts.Timeout = 8 * time.Second
		opts.MaxSecretFiles = 600
		opts.MaxProjects = 120
	case ProfileStandard, "":
		opts.Profile = ProfileStandard
	default:
		return opts, fmt.Errorf("unknown profile %q (use quick, standard or full)", profile)
	}

	if timeout > 0 {
		if timeout < 200*time.Millisecond {
			return opts, fmt.Errorf("--timeout must be at least 200ms")
		}
		if timeout > 60*time.Second {
			return opts, fmt.Errorf("--timeout must be at most 60s")
		}
		opts.Timeout = timeout
	}
	if maxFiles > 0 {
		if maxFiles < 10 {
			return opts, fmt.Errorf("--max-files must be at least 10")
		}
		if maxFiles > 5000 {
			return opts, fmt.Errorf("--max-files must be at most 5000")
		}
		opts.MaxSecretFiles = maxFiles
	}
	if maxProjects > 0 {
		if maxProjects > 1000 {
			return opts, fmt.Errorf("--max-projects must be at most 1000")
		}
		opts.MaxProjects = maxProjects
	}
	return opts, nil
}
