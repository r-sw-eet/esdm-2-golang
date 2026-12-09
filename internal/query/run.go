package query

import (
	"cmp"
	"slices"
	"strings"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

// Run answers a request: `{ items, total }` (0008 section 5), plus `facets` and `hits` on a search index (0009
// section 7). A request that does not fit is a *pure.APIError; any other error is the store's.
func Run(plan *Plan, rows Rows, raw string) (*pure.Object, error) {
	params, refused := pure.ParseParams(plan.Query, plan.Schema, raw)
	if refused != nil {
		return nil, refused
	}
	if plan.Search != nil {
		return plan.search(rows, params)
	}
	size, before := int64(1), int64(0)
	sort := SortDocument(nil)
	if plan.IsList {
		size, before = Paging(params)
		sort = SortDocument(plan.Order(params))
	}
	found, total, err := rows.Page(plan.Filter(params, ""), sort, size, before)
	if err != nil {
		return nil, err
	}
	return pure.NewObject("items", plan.shown(found), "total", pure.Number(total)), nil
}

// Shown is a stored row as an answer shows it: the columns in model order, null where the row has none.
func (p *Plan) Shown(doc *pure.Object) *pure.Object {
	row := pure.NewObject()
	for _, column := range p.Columns {
		row.Set(column, pure.Clone(doc.At(column)))
	}
	return row
}

func (p *Plan) shown(docs []*pure.Object) []any {
	items := make([]any, 0, len(docs))
	for _, doc := range docs {
		items = append(items, p.Shown(doc))
	}
	return items
}

// scored is a row as it was scored, with what its order needs worked out once.
type scored struct {
	doc      *pure.Object
	hit      Hit
	distance *int64
	copies   []*string
}

func (p *Plan) score(doc *pure.Object, words []QueryWord, near *[2]float64, sort []SortKey) (scored, bool) {
	hit, ok := p.Search.Hit(doc, words)
	if !ok {
		return scored{}, false
	}
	s := scored{doc: doc, hit: hit, copies: make([]*string, len(sort))}
	if geo := p.Search.Geo; near != nil && geo[0] != "" {
		lat, okLat := doc.At(geo[0]).(interface{ Float64() (float64, error) })
		lng, okLng := doc.At(geo[1]).(interface{ Float64() (float64, error) })
		if okLat && okLng {
			a, _ := lat.Float64()
			b, _ := lng.Float64()
			d := pure.DistanceM(near[0], near[1], a, b)
			s.distance = &d
		}
	}
	for i, key := range sort {
		if text, ok := doc.At(key.Field).(string); ok && key.Kind == ByField && key.Text {
			c := pure.SortCopy(text)
			s.copies[i] = &c
		}
	}
	return s, true
}

func compareOptional[T cmp.Ordered](a, b *T) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	}
	return cmp.Compare(*a, *b)
}

// compareField orders two values of a row: texts by bytes, numbers, booleans, null first; other pairs tie.
func compareField(a, b any) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	}
	if rank(a) != rank(b) {
		return 0
	}
	return compareValues(a, b)
}

func keyText(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return pure.Text(value)
}

func (s *scored) order(other *scored, sort []SortKey) int {
	for i, key := range sort {
		var c int
		switch key.Kind {
		case ByRelevance:
			c = cmp.Compare(other.hit.Score, s.hit.Score)
		case ByDistance:
			// A row without a point comes after all that have one.
			c = cmp.Or(cmp.Compare(boolRank(s.distance == nil), boolRank(other.distance == nil)), compareOptional(s.distance, other.distance))
		default:
			c = cmp.Or(compareOptional(s.copies[i], other.copies[i]), compareField(s.doc.At(key.Field), other.doc.At(key.Field)))
			if key.Descending {
				c = -c
			}
		}
		if c != 0 {
			return c
		}
	}
	return strings.Compare(keyText(s.doc.At(KeyPath)), keyText(other.doc.At(KeyPath)))
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// tally is, per value of a facet, the rows that hold it, each row once; only a text is a value.
func tally(docs []*pure.Object, facet string) map[string]int64 {
	out := map[string]int64{}
	for _, doc := range docs {
		seen := map[string]bool{}
		for _, value := range textsOf(doc.At(facet)) {
			if !seen[value] {
				seen[value] = true
				out[value]++
			}
		}
	}
	return out
}

// facetList orders the counts by count, highest first, then by value in byte order.
func facetList(counts map[string]int64) []any {
	values := make([]string, 0, len(counts))
	for value := range counts {
		values = append(values, value)
	}
	slices.SortFunc(values, func(a, b string) int { return cmp.Or(cmp.Compare(counts[b], counts[a]), strings.Compare(a, b)) })
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = pure.NewObject("value", value, "count", pure.Number(counts[value]))
	}
	return out
}

// found is the page in order with what each row scored, the total, and the facet counts.
type found struct {
	page   []scored
	total  int64
	facets []map[string]int64
}

func (p *Plan) search(rows Rows, params *pure.Object) (*pure.Object, error) {
	var near *[2]float64
	if text, ok := params.At("near").(string); ok {
		point, refused := Point(p.Query, text)
		if refused != nil {
			return nil, refused
		}
		near = &point
	}
	sort := p.Order(params)
	if near == nil && slices.ContainsFunc(sort, func(k SortKey) bool { return k.Kind == ByDistance }) {
		return nil, pure.BadParameter(p.Query, "near", "sort by distance needs near", "INVALID_PARAMETER")
	}
	filter := p.Filter(params, "")
	q, _ := params.At("q").(string)
	if strings.TrimSpace(q) == "" {
		if near == nil {
			return p.listed(rows, params, filter, sort)
		}
		docs, err := rows.Find(filter)
		if err != nil {
			return nil, err
		}
		facets, err := p.counted(rows, params)
		if err != nil {
			return nil, err
		}
		return p.answer(p.ranked(docs, nil, near, sort, params, facets), true), nil
	}
	stored, err := rows.Vocabulary()
	if err != nil {
		return nil, err
	}
	branch := map[string]bool{}
	for _, field := range p.Search.BranchFields {
		words, err := rows.Distinct("_words." + field)
		if err != nil {
			return nil, err
		}
		for word := range words {
			branch[word] = true
		}
	}
	words := p.Search.QueryWords(q, stored, branch)
	hits := near != nil || len(words) > 0
	if len(words) == 0 || slices.ContainsFunc(words, func(w QueryWord) bool { return len(w.earns) == 0 }) {
		return p.answer(found{facets: make([]map[string]int64, len(p.Facets))}, hits), nil
	}
	admitted := p.Search.WordFilter(words)
	docs, err := rows.Find(both(admitted, filter))
	if err != nil {
		return nil, err
	}
	var facets []map[string]int64
	for _, facet := range p.Facets {
		own := docs
		if p.names(params, facet) {
			if own, err = rows.Find(both(admitted, p.Filter(params, facet))); err != nil {
				return nil, err
			}
		}
		var hit []*pure.Object
		for _, doc := range own {
			if _, ok := p.Search.Hit(doc, words); ok {
				hit = append(hit, doc)
			}
		}
		facets = append(facets, tally(hit, facet))
	}
	return p.answer(p.ranked(docs, words, near, sort, params, facets), hits), nil
}

// ranked scores the rows, orders them and cuts the page.
func (p *Plan) ranked(docs []*pure.Object, words []QueryWord, near *[2]float64, sort []SortKey, params *pure.Object, facets []map[string]int64) found {
	var all []scored
	for _, doc := range docs {
		if s, ok := p.score(doc, words, near, sort); ok {
			all = append(all, s)
		}
	}
	slices.SortStableFunc(all, func(a, b scored) int { return a.order(&b, sort) })
	size, before := Paging(params)
	total := int64(len(all))
	out := found{total: total, facets: facets}
	if before < total {
		out.page = all[before:min(total, before+size)]
	}
	return out
}

// counted are the facet counts without words, each over the rows its own filter admits.
func (p *Plan) counted(rows Rows, params *pure.Object) ([]map[string]int64, error) {
	var out []map[string]int64
	for _, facet := range p.Facets {
		docs, err := rows.Find(p.Filter(params, facet))
		if err != nil {
			return nil, err
		}
		out = append(out, tally(docs, facet))
	}
	return out, nil
}

// listed is a search without words and without a point: every row scores alike, so the store orders and pages.
func (p *Plan) listed(rows Rows, params, filter *pure.Object, sort []SortKey) (*pure.Object, error) {
	size, before := Paging(params)
	docs, total, err := rows.Page(filter, SortDocument(sort), size, before)
	if err != nil {
		return nil, err
	}
	facets, err := p.counted(rows, params)
	if err != nil {
		return nil, err
	}
	out := pure.NewObject("items", p.shown(docs), "total", pure.Number(total))
	p.addFacets(out, facets)
	return out, nil
}

func (p *Plan) answer(f found, hits bool) *pure.Object {
	items := make([]any, 0, len(f.page))
	beside := make([]any, 0, len(f.page))
	for i := range f.page {
		items = append(items, p.Shown(f.page[i].doc))
		beside = append(beside, p.beside(&f.page[i]))
	}
	out := pure.NewObject("items", items, "total", pure.Number(f.total))
	p.addFacets(out, f.facets)
	if hits {
		out.Set("hits", beside)
	}
	return out
}

// beside is the hit that stands beside a row of the page.
func (p *Plan) beside(s *scored) *pure.Object {
	matched := []any{}
	for i, f := range p.Search.Fields {
		if s.hit.Matched[i] {
			matched = append(matched, f.Field)
		}
	}
	hit := pure.NewObject("matchedIn", matched)
	if s.distance != nil {
		hit.Set("distance", pure.Number(*s.distance))
	}
	return hit
}

func (p *Plan) addFacets(out *pure.Object, counts []map[string]int64) {
	if len(p.Facets) == 0 {
		return
	}
	facets := pure.NewObject()
	for i, facet := range p.Facets {
		facets.Set(facet, facetList(counts[i]))
	}
	out.Set("facets", facets)
}
