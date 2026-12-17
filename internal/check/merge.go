package check

import "sort"

// MergeReport combines a finished baseline report with freshly computed
// results for the given check IDs. It is used for partial reruns (for example
// after choosing project roots in the dashboard): unaffected checks keep their
// baseline results, while the named checks are replaced by their fresh
// results. The summary, grade, verdict, cause and evidence are recomputed from
// the merged results, and the finished time and duration are updated to cover
// the rerun. The baseline report is not modified.
//
// When base is nil the fresh report is returned as-is; when fresh is nil or no
// IDs are given the baseline is returned unchanged.
func MergeReport(base, fresh *Report, ids ...string) *Report {
	if base == nil {
		return fresh
	}
	if fresh == nil || len(ids) == 0 {
		return base
	}

	merged := *base
	merged.Results = append([]Result(nil), base.Results...)

	freshByID := make(map[string]Result, len(fresh.Results))
	for _, res := range fresh.Results {
		freshByID[res.ID] = res
	}
	for _, id := range ids {
		res, ok := freshByID[id]
		if !ok {
			continue
		}
		replaced := false
		for i := range merged.Results {
			if merged.Results[i].ID == id {
				merged.Results[i] = res
				replaced = true
				break
			}
		}
		if !replaced {
			merged.Results = append(merged.Results, res)
		}
	}

	// Keep the canonical check order regardless of insertion order.
	order := make(map[string]int, len(Definitions))
	for i, def := range Definitions {
		order[def.ID] = i
	}
	sort.SliceStable(merged.Results, func(i, j int) bool {
		return order[merged.Results[i].ID] < order[merged.Results[j].ID]
	})

	merged.Summary = Summary{}
	finalize(&merged)
	return &merged
}
