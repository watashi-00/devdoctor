package check

import (
	"fmt"
	"strings"
)

// CheckIDs returns every check identifier in execution order.
func CheckIDs() []string {
	ids := make([]string, 0, len(Definitions))
	for _, def := range Definitions {
		ids = append(ids, def.ID)
	}
	return ids
}

// selectionSet expands the values of --only or --skip into a lookup set.
// Values may be repeated and may contain comma-separated identifiers.
func selectionSet(values []string) map[string]bool {
	set := map[string]bool{}
	for _, raw := range values {
		for _, part := range strings.Split(raw, ",") {
			name := strings.ToLower(strings.TrimSpace(part))
			if name == "" {
				continue
			}
			set[name] = true
		}
	}
	return set
}

// selectionError validates raw --only/--skip values and reports unknown names.
func selectionError(only, skip []string) error {
	known := map[string]bool{}
	for _, def := range Definitions {
		known[def.ID] = true
	}
	check := func(values []string, flag string) error {
		for _, raw := range values {
			for _, part := range strings.Split(raw, ",") {
				name := strings.ToLower(strings.TrimSpace(part))
				if name == "" {
					continue
				}
				if !known[name] {
					return fmt.Errorf("unknown check %q for %s (valid: %s)", strings.TrimSpace(part), flag, strings.Join(CheckIDs(), ", "))
				}
			}
		}
		return nil
	}
	if err := check(only, "--only"); err != nil {
		return err
	}
	if err := check(skip, "--skip"); err != nil {
		return err
	}
	onlySet, skipSet := selectionSet(only), selectionSet(skip)
	for _, id := range CheckIDs() {
		if onlySet[id] && skipSet[id] {
			return fmt.Errorf("check %q is listed in both --only and --skip", id)
		}
	}
	return nil
}

// ResolveSelection validates the requested --only and --skip values against
// the known check identifiers and returns canonical, de-duplicated lists in
// execution order. Either list may be nil.
func ResolveSelection(only, skip []string) ([]string, []string, error) {
	if err := selectionError(only, skip); err != nil {
		return nil, nil, err
	}
	onlySet, skipSet := selectionSet(only), selectionSet(skip)
	var canonicalOnly, canonicalSkip []string
	for _, id := range CheckIDs() {
		if onlySet[id] {
			canonicalOnly = append(canonicalOnly, id)
		}
		if skipSet[id] {
			canonicalSkip = append(canonicalSkip, id)
		}
	}
	return canonicalOnly, canonicalSkip, nil
}

// Selected reports whether a check identifier runs under the given --only and
// --skip values. Values may be comma-separated, matching the CLI semantics: an
// empty --only selects every check, and --skip always removes a check.
func Selected(id string, only, skip []string) bool {
	onlySet, skipSet := selectionSet(only), selectionSet(skip)
	if len(onlySet) > 0 && !onlySet[id] {
		return false
	}
	return !skipSet[id]
}

// skipReasonFor returns why a check is not run for this selection, or "" when
// the check should run. Disabled-by-selection is different from a check that
// decides on its own to skip (for example when git is not installed).
func skipReasonFor(id string, only, skip map[string]bool) string {
	if len(only) > 0 && !only[id] {
		return "Not selected for this run (--only)."
	}
	if skip[id] {
		return "Skipped for this run (--skip)."
	}
	return ""
}
