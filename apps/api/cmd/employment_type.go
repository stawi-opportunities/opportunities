package main

import (
	"sort"
	"strings"
)

// employmentTypeAliases maps every spelling a source sends for a type of
// employment to the one key the SPA labels (ui/app/src/utils/labels.ts).
// Keys are compared after employmentTypeKey folds case, spaces and hyphens.
// The ingest normalisation stores these keys for new rows; folding them
// again here, at query time, merges the rows stored before it, so the job
// type facet never offers "Contract" twice or a "Job" that matches nothing
// useful.
var employmentTypeAliases = map[string]string{
	"full_time": "full_time", "fulltime": "full_time", "permanent": "full_time",
	"fulltime_permanent": "full_time", "full_time_permanent": "full_time",
	"permanent_full_time": "full_time", "regular": "full_time",

	"part_time": "part_time", "parttime": "part_time",

	"contract": "contract", "contractor": "contract", "contractual": "contract",
	"consultancy": "contract", "consultant": "contract", "under_contract": "contract",
	"fixed_term": "contract", "fixed": "contract", "fulltime_fixed_term": "contract",
	"full_time_fixed_term": "contract", "contract_to_hire": "contract",

	"temporary": "temporary", "temp": "temporary", "seasonal": "temporary",

	"internship": "internship", "intern": "internship", "attachment": "internship",
	"industrial_attachment": "internship",

	"volunteer": "volunteer", "volunteering": "volunteer", "volunteer_opportunity": "volunteer",

	"freelance": "freelance", "freelancer": "freelance",
	"apprenticeship": "apprenticeship",
	"per_diem":       "per_diem",
	"casual":         "casual",
	"other":          "other",
}

// employmentTypeNone are values that say nothing about the employment:
// "job" is what some boards put in the field for every listing.
var employmentTypeNone = map[string]bool{
	"": true, "job": true, "jobs": true, "na": true, "n_a": true, "none": true,
	"unknown": true, "not_specified": true, "unspecified": true,
}

// employmentTypeKey folds case, spaces and hyphens: "Full-Time",
// "full time" and "FULL_TIME" are all "full_time".
func employmentTypeKey(v string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(v), func(r rune) bool {
		return r == ' ' || r == '-' || r == '_' || r == '\t' || r == ' '
	}), "_")
}

// canonicalEmploymentType is the facet key of a stored employment type:
// its alias's key, its own folded key when no alias knows it, and false for
// a value that says nothing ("job").
func canonicalEmploymentType(v string) (string, bool) {
	k := employmentTypeKey(v)
	if employmentTypeNone[k] {
		return "", false
	}
	if c, ok := employmentTypeAliases[k]; ok {
		return c, true
	}
	return k, true
}

// employmentTypeStoredForms are the stored values a filter on value
// matches: every alias of its canonical key, spelled with underscores,
// spaces and hyphens (the worker lower-cases what it stores). An
// unknown value matches its own spellings.
func employmentTypeStoredForms(value string) []string {
	canon, ok := canonicalEmploymentType(value)
	if !ok {
		return nil
	}
	keys := []string{canon}
	for alias, c := range employmentTypeAliases {
		if c == canon && alias != canon {
			keys = append(keys, alias)
		}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(keys)*3)
	for _, k := range keys {
		for _, form := range []string{k, strings.ReplaceAll(k, "_", " "), strings.ReplaceAll(k, "_", "-")} {
			if !seen[form] {
				seen[form] = true
				out = append(out, form)
			}
		}
	}
	sort.Strings(out)
	return out
}

// foldEmploymentTypeBuckets merges facet buckets that are spellings of one
// type and drops the ones that say nothing.
func foldEmploymentTypeBuckets(in map[string]int) map[string]int {
	out := make(map[string]int, len(in))
	for k, n := range in {
		if c, ok := canonicalEmploymentType(k); ok {
			out[c] += n
		}
	}
	return out
}
