package query

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/r-sw-eet/esdm-2-golang/internal/model"
	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
)

const (
	annotations      = "esdm-extensions.io/"
	facetsAnnotation = annotations + "facets"
	exact            = 1.0
	prefixShare      = 0.5
	typoShare        = 0.25
	// half is the share of a match on a second spelling, and of one through a cut verb prefix.
	half = 0.5
)

var verbPrefixes = []string{"be", "ge", "ver", "zer", "ent", "er", "miss"}

// Weighted is a search field with its weight.
type Weighted struct {
	Field  string
	Weight float64
}

// Spec is how the words of a read model match (0009 section 1).
type Spec struct {
	Fields []Weighted
	// Prefix is the shortest query word that also matches a word start; 0 is off.
	Prefix int
	// Typos are the lengths from which 1 and 2 typos are allowed; Typos[0] 0 is off.
	Typos          [2]int
	SecondSpelling bool
	// Synonyms are the lines of `search-synonyms`, as written.
	Synonyms [][2][]string
	Stemming bool
	// BranchFields are the fields whose words a cut verb prefix may leave; nil is off.
	BranchFields []string
	// Geo are the latitude and longitude fields, "" without a geo-point.
	Geo [2]string
}

// ParseSpec reads the search index of a read model, nil for a plain one.
func ParseSpec(rm *model.ReadModel) (*Spec, error) {
	at := func(key string) (string, bool) { return rm.Annotation(annotations + key) }
	raw, ok := at("search-fields")
	if !rm.IsSearchIndex() || !ok {
		return nil, nil
	}
	fail := func(setting, value string) error {
		return fmt.Errorf("read model %s (0009 E9): %s %q", rm.Name, setting, value)
	}
	spec := &Spec{Prefix: 3, Typos: [2]int{5, 9}, SecondSpelling: true}
	for _, entry := range listed(raw) {
		field, weight := entry, 1.0
		if f, w, cut := strings.Cut(entry, "^"); cut {
			parsed, err := strconv.ParseFloat(strings.TrimSpace(w), 64)
			if err != nil || parsed <= 0 || math.Trunc(parsed*2) != parsed*2 {
				return nil, fmt.Errorf("read model %s (0009 E2): weight %s", rm.Name, w)
			}
			field, weight = strings.TrimSpace(f), parsed
		}
		spec.Fields = append(spec.Fields, Weighted{field, weight})
	}
	if text, ok := at("search-prefix"); ok {
		n, whole := wholeNumber(text)
		switch {
		case text == "off":
			spec.Prefix = 0
		case whole && n >= 1:
			spec.Prefix = n
		default:
			return nil, fail("search-prefix", text)
		}
	}
	if text, ok := at("search-typos"); ok {
		a, b, cut := strings.Cut(text, ",")
		one, okA := wholeNumber(a)
		two, okB := wholeNumber(b)
		switch {
		case text == "off":
			spec.Typos = [2]int{}
		case cut && okA && okB && one >= 1 && one <= two:
			spec.Typos = [2]int{one, two}
		default:
			return nil, fail("search-typos", text)
		}
	}
	if text, ok := at("search-second-spelling"); ok {
		if text != "on" && text != "off" {
			return nil, fail("search-second-spelling", text)
		}
		spec.SecondSpelling = text == "on"
	}
	if text, ok := at("search-stemming"); ok {
		if text != "off" && text != "light" {
			return nil, fail("search-stemming", text)
		}
		spec.Stemming = text == "light"
	}
	synonyms, _ := at("search-synonyms")
	for _, line := range strings.Split(synonyms, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		word, others, cut := strings.Cut(line, "=")
		if !cut {
			return nil, fail("search-synonyms", line)
		}
		spec.Synonyms = append(spec.Synonyms, [2][]string{{strings.TrimSpace(word)}, listed(others)})
	}
	if text, _ := at("search-prefixes"); strings.TrimSpace(text) != "" {
		text = strings.TrimSpace(text)
		if text == "branches" {
			spec.BranchFields = []string{"branchTitles"}
		} else if named, cut := strings.CutPrefix(text, "branches:"); cut {
			spec.BranchFields = listed(named)
		} else {
			return nil, fail("search-prefixes", text)
		}
	}
	if text, ok := at("geo-point"); ok {
		parts := listed(text)
		if len(parts) != 2 {
			return nil, fmt.Errorf("read model %s (0009 E7): geo-point needs two fields", rm.Name)
		}
		spec.Geo = [2]string{parts[0], parts[1]}
	}
	return spec, nil
}

func (s *Spec) normalize(word string) string {
	if s.Stemming {
		return pure.Stem(word)
	}
	return word
}

func textsOf(value any) []string {
	switch v := value.(type) {
	case string:
		return []string{v}
	case []any:
		var out []string
		for _, item := range v {
			if text, ok := item.(string); ok {
				out = append(out, text)
			}
		}
		return out
	}
	return nil
}

// Index is the words of a row and their second spellings, per search field and each once: `_words` and `_second`.
func (s *Spec) Index(row *pure.Object) (words, second *pure.Object) {
	words, second = pure.NewObject(), pure.NewObject()
	for _, f := range s.Fields {
		lists := [2][]any{{}, {}}
		known := [2]map[string]bool{{}, {}}
		for _, text := range textsOf(row.At(f.Field)) {
			for _, pair := range pure.WordsWithSecond(text) {
				for i, word := range pair {
					if word == "" || i == 1 && !s.SecondSpelling {
						continue
					}
					word = s.normalize(word)
					if !known[i][word] {
						known[i][word] = true
						lists[i] = append(lists[i], word)
					}
				}
			}
		}
		words.Set(f.Field, lists[0])
		second.Set(f.Field, lists[1])
	}
	return words, second
}

// WordPaths are the hidden word lists a search reads: `_words` always, `_second` only when it is filled.
func (s *Spec) WordPaths() []string {
	parts := []string{"_words"}
	if s.SecondSpelling {
		parts = append(parts, "_second")
	}
	var out []string
	for _, part := range parts {
		for _, f := range s.Fields {
			out = append(out, part+"."+f.Field)
		}
	}
	return out
}

// synonymMap is word to the words it also matches exactly, both directions of every line.
func (s *Spec) synonymMap() map[string]map[string]bool {
	out := map[string]map[string]bool{}
	fold := func(text string) (string, bool) {
		words := pure.Words(text)
		if len(words) == 0 {
			return "", false
		}
		return s.normalize(words[0]), true
	}
	add := func(a, b string) {
		if out[a] == nil {
			out[a] = map[string]bool{}
		}
		out[a][b] = true
	}
	for _, line := range s.Synonyms {
		a, ok := fold(line[0][0])
		if !ok {
			continue
		}
		for _, target := range line[1] {
			if b, ok := fold(target); ok {
				add(a, b)
				add(b, a)
			}
		}
	}
	return out
}

// factor is the match of a query word on a stored word: 1 exact, 1/2 prefix, 1/4 typo, 0 none.
func (s *Spec) factor(word, stored string) float64 {
	if word == stored {
		return exact
	}
	length := utf8.RuneCountInString(word)
	if s.Prefix > 0 && length >= s.Prefix && strings.HasPrefix(stored, word) {
		return prefixShare
	}
	allowed := 0
	switch {
	case s.Typos[0] == 0:
		return 0
	case length >= s.Typos[1]:
		allowed = 2
	case length >= s.Typos[0]:
		allowed = 1
	default:
		return 0
	}
	if pure.OSADistance(word, stored, allowed) <= allowed {
		return typoShare
	}
	return 0
}

// QueryWord is one word of `q`: the stored words it matches with the factor of each, and its share of their points.
type QueryWord struct {
	share float64
	earns map[string]float64
}

// QueryWords are the words of `q`, each once. One that no row stores may lose a verb prefix that leaves a word of the
// branch fields; stored and branch are the words the rows hold.
func (s *Spec) QueryWords(q string, stored, branch map[string]bool) []QueryWord {
	synonyms := s.synonymMap()
	seen := map[string]bool{}
	var out []QueryWord
	for _, word := range pure.Words(q) {
		word = s.normalize(word)
		if seen[word] {
			continue
		}
		seen[word] = true
		share := 1.0
		if s.BranchFields != nil && !stored[word] {
			for _, prefix := range verbPrefixes {
				if rest, cut := strings.CutPrefix(word, prefix); cut && branch[rest] {
					word, share = rest, half
					break
				}
			}
		}
		earns := map[string]float64{}
		for other := range stored {
			factor := s.factor(word, other)
			if synonyms[word][other] {
				factor = exact
			}
			if factor > 0 {
				earns[other] = factor
			}
		}
		out = append(out, QueryWord{share: share, earns: earns})
	}
	return out
}

// WordFilter is the filter of the rows every word has a match in: exactly the rows Hit admits.
func (s *Spec) WordFilter(words []QueryWord) *pure.Object {
	paths := s.WordPaths()
	var parts []any
	for _, word := range words {
		matching := make([]any, 0, len(word.earns))
		for w := range word.earns {
			matching = append(matching, w)
		}
		slices.SortFunc(matching, func(a, b any) int { return strings.Compare(a.(string), b.(string)) })
		var either []any
		for _, path := range paths {
			either = append(either, pure.NewObject(path, pure.NewObject("$in", matching)))
		}
		parts = append(parts, pure.NewObject("$or", either))
	}
	if len(parts) == 1 {
		return parts[0].(*pure.Object)
	}
	return pure.NewObject("$and", parts)
}

// Hit is the score of a row and the search fields its words matched in.
type Hit struct {
	Score   float64
	Matched []bool
}

func storedWords(row *pure.Object, part, field string) []any {
	lists, _ := row.At(part).(*pure.Object)
	words, _ := lists.At(field).([]any)
	return words
}

// Hit scores a stored row against the words; false when a word matches in no search field.
func (s *Spec) Hit(row *pure.Object, words []QueryWord) (Hit, bool) {
	hit := Hit{Matched: make([]bool, len(s.Fields))}
	for _, word := range words {
		best := 0.0
		for i, f := range s.Fields {
			earned := func(part string) float64 {
				most := 0.0
				for _, w := range storedWords(row, part, f.Field) {
					if text, ok := w.(string); ok {
						most = max(most, word.earns[text])
					}
				}
				return most
			}
			here := max(earned("_words"), earned("_second")*half)
			hit.Matched[i] = hit.Matched[i] || here > 0
			best = max(best, here*f.Weight*word.share)
		}
		if best == 0 {
			return Hit{}, false
		}
		hit.Score += best
	}
	return hit, true
}

// Point reads `near` as `<lat>,<lng>`, or refuses it with 400 (0009 section 6).
func Point(query, near string) ([2]float64, *pure.APIError) {
	shape := pure.BadParameter(query, "near", "near must be a point <lat>,<lng>", "INVALID_PARAMETER")
	decimal := func(text string) bool {
		text = strings.TrimPrefix(strings.TrimSpace(text), "-")
		whole, fraction, dotted := strings.Cut(text, ".")
		if !dotted {
			fraction = "0"
		}
		digits := func(p string) bool {
			return p != "" && !strings.ContainsFunc(p, func(c rune) bool { return c < '0' || c > '9' })
		}
		return digits(whole) && digits(fraction)
	}
	lat, lng, cut := strings.Cut(near, ",")
	if !cut || !decimal(lat) || !decimal(lng) {
		return [2]float64{}, shape
	}
	a, errA := strconv.ParseFloat(strings.TrimSpace(lat), 64)
	b, errB := strconv.ParseFloat(strings.TrimSpace(lng), 64)
	if errA != nil || errB != nil {
		return [2]float64{}, shape
	}
	if a < -90 || a > 90 || b < -180 || b > 180 {
		return [2]float64{}, pure.BadParameter(query, "near", "near must lie within latitude -90 to 90 and longitude -180 to 180", "INVALID_PARAMETER")
	}
	return [2]float64{a, b}, nil
}
