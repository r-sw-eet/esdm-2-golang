package emit

import (
	"encoding/json"
	"strconv"

	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// searchPart is the `search` entry of a list query over a search index (1003 section 2), nil for any other query.
func searchPart(q *model.Query, rm *model.ReadModel) any {
	if rm == nil || !q.IsList {
		return nil
	}
	spec := searchSpec(rm)
	if spec == nil {
		return nil
	}
	fields := []any{}
	for _, f := range spec.Fields {
		fields = append(fields, pure.NewObject("name", key(f.Field), "weight", weightNumber(f.Weight)))
	}
	var prefix, typos, branches any
	if spec.Prefix > 0 {
		prefix = pure.Number(spec.Prefix)
	}
	if spec.Typos[0] > 0 {
		typos = []any{pure.Number(spec.Typos[0]), pure.Number(spec.Typos[1])}
	}
	if spec.BranchFields != nil {
		branches = texts(spec.BranchFields)
	}
	synonyms := []any{}
	for _, line := range spec.Synonyms {
		synonyms = append(synonyms, []any{line[0][0], texts(line[1])})
	}
	stemming := "off"
	if spec.Stemming {
		stemming = "light"
	}
	settings := pure.NewObject("search-prefix", prefix, "search-typos", typos, "search-second-spelling", spec.SecondSpelling,
		"search-synonyms", synonyms, "search-stemming", stemming, "search-prefixes", branches)
	facets := texts(facetsOf(q))
	near := spec.Geo[0] != "" && q.Parameters.Has("near")
	return pure.NewObject("fields", fields, "settings", settings, "facets", facets, "near", near)
}

// weightNumber is a weight as the other generators print it: a whole number without a fraction.
func weightNumber(weight float64) any {
	return json.Number(strconv.FormatFloat(weight, 'f', -1, 64))
}
