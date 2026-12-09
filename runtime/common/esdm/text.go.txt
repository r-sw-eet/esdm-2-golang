package esdm

import (
	"math"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

func letterOrDigit(c rune) bool {
	return unicode.In(c, unicode.Lu, unicode.Ll, unicode.Lt, unicode.Lm, unicode.Lo, unicode.Nd)
}

func asciiOnly(text string) bool {
	for i := 0; i < len(text); i++ {
		if text[i] >= 0x80 {
			return false
		}
	}
	return true
}

// wordPieces are steps 1 to 4 of the sort copy; umlauts false keeps `ä` for the mark removal (a second spelling).
func wordPieces(text string, umlauts bool) []string {
	if asciiOnly(text) {
		return strings.FieldsFunc(strings.ToLower(text), func(c rune) bool {
			return !('a' <= c && c <= 'z' || '0' <= c && c <= '9')
		})
	}
	var folded strings.Builder
	for _, c := range strings.ToLower(norm.NFC.String(text)) {
		switch {
		case c == 'ä' && umlauts:
			folded.WriteString("ae")
		case c == 'ö' && umlauts:
			folded.WriteString("oe")
		case c == 'ü' && umlauts:
			folded.WriteString("ue")
		case c == 'ß':
			folded.WriteString("ss")
		default:
			folded.WriteRune(c)
		}
	}
	bare := strings.Map(func(c rune) rune {
		if unicode.Is(unicode.Mn, c) {
			return -1
		}
		return c
	}, norm.NFD.String(folded.String()))
	return strings.FieldsFunc(bare, func(c rune) bool { return !letterOrDigit(c) })
}

// Words are the words of a text: lower case, `ä` as `ae`, `ß` as `ss`, accents off, cut at everything that is not a
// letter or a decimal digit.
func Words(text string) []string {
	return wordPieces(text, true)
}

// WordsWithSecond is each word with its second spelling (`ü` as `u`), when the word had `ä`, `ö` or `ü`.
func WordsWithSecond(text string) [][2]string {
	first, second := wordPieces(text, true), wordPieces(text, false)
	out := make([][2]string, len(first))
	for i, word := range first {
		out[i][0] = word
		if len(first) == len(second) && second[i] != word {
			out[i][1] = second[i]
		}
	}
	return out
}

// Memo is a memo bounded by its entries: cleared whole when full, so it never grows past its limit.
type Memo[V any] struct {
	mu      sync.Mutex
	limit   int
	entries map[string]V
}

func NewMemo[V any](limit int) *Memo[V] {
	return &Memo[V]{limit: limit, entries: map[string]V{}}
}

// GetOr is the value of a key, made once while it stays in the memo.
func (m *Memo[V]) GetOr(key string, build func() V) V {
	m.mu.Lock()
	defer m.mu.Unlock()
	if known, ok := m.entries[key]; ok {
		return known
	}
	if len(m.entries) >= m.limit {
		clear(m.entries)
	}
	value := build()
	m.entries[key] = value
	return value
}

func (m *Memo[V]) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.entries)
}

// FoldedLimit is the sort copies kept: folding a text is the costly part of an order, and the same names recur.
const FoldedLimit = 50_000

var folded = NewMemo[string](FoldedLimit)

// SortCopy is the sort copy: the words, each digit run without leading zeros and with its length in front as two
// digits, joined by one space.
func SortCopy(text string) string {
	return folded.GetOr(text, func() string {
		words := Words(text)
		for i, word := range words {
			words[i] = digitRuns(word)
		}
		return strings.Join(words, " ")
	})
}

func digitRuns(word string) string {
	var out strings.Builder
	var run []rune
	flush := func() {
		if len(run) == 0 {
			return
		}
		trimmed := []rune(strings.TrimLeft(string(run), "0"))
		if len(trimmed) == 0 {
			trimmed = []rune{'0'}
		}
		for len(trimmed) > 0 {
			chunk := trimmed[:min(99, len(trimmed))]
			trimmed = trimmed[len(chunk):]
			if len(chunk) < 10 {
				out.WriteByte('0')
			}
			out.WriteString(strconv.Itoa(len(chunk)))
			out.WriteString(string(chunk))
		}
		run = run[:0]
	}
	for _, c := range word {
		if unicode.Is(unicode.Nd, c) {
			run = append(run, c)
		} else {
			flush()
			out.WriteRune(c)
		}
	}
	flush()
	return out.String()
}

var stemSuffixes = []string{"ern", "em", "en", "er", "es", "e", "s", "n"}

// Stem is the light German stemmer: it cuts the longest suffix that keeps `ue`, `ae` and `oe` whole, only when at
// least 5 characters remain; a shorter suffix is never tried for length.
func Stem(word string) string {
	for _, suffix := range stemSuffixes {
		rest, found := strings.CutSuffix(word, suffix)
		if !found {
			continue
		}
		if suffix[0] == 'e' && rest != "" && strings.ContainsRune("aou", rune(rest[len(rest)-1])) {
			continue
		}
		if utf8.RuneCountInString(rest) >= 5 {
			return rest
		}
		return word
	}
	return word
}

// OSADistance is the optimal string alignment distance (insert, delete, replace, or swap two neighbours) in code
// points, cut off above limit: anything further is limit + 1.
func OSADistance(a, b string, limit int) int {
	s, t := []rune(a), []rune(b)
	if gap := len(s) - len(t); gap > limit || -gap > limit {
		return limit + 1
	}
	before := make([]int, len(t)+1)
	previous := make([]int, len(t)+1)
	current := make([]int, len(t)+1)
	for j := range previous {
		previous[j] = j
	}
	for i := 1; i <= len(s); i++ {
		current[0] = i
		best := i
		for j := 1; j <= len(t); j++ {
			cost := 1
			if s[i-1] == t[j-1] {
				cost = 0
			}
			d := min(previous[j]+1, current[j-1]+1, previous[j-1]+cost)
			if i > 1 && j > 1 && s[i-1] == t[j-2] && s[i-2] == t[j-1] {
				d = min(d, before[j-2]+1)
			}
			current[j] = d
			best = min(best, d)
		}
		if best > limit {
			return limit + 1
		}
		before, previous, current = previous, current, before
	}
	return min(previous[len(t)], limit+1)
}

// DistanceM is the haversine distance on a sphere of 6,371,000 m, in whole meters, a half rounding up.
func DistanceM(lat1, lng1, lat2, lng2 float64) int64 {
	radians := func(degrees float64) float64 { return degrees * math.Pi / 180 }
	p1, p2 := radians(lat1), radians(lat2)
	dp, dl := radians(lat2-lat1), radians(lng2-lng1)
	a := math.Pow(math.Sin(dp/2), 2) + math.Cos(p1)*math.Cos(p2)*math.Pow(math.Sin(dl/2), 2)
	d := 2 * 6371000 * math.Asin(math.Sqrt(math.Min(a, 1)))
	return int64(math.Floor(d + 0.5))
}

// Reindex is M14 `reindex` of a row without a search index: the sort copy of each sorted text field under `_sort`.
func Reindex(row *Object, sorted []string) *Object {
	copies := NewObject()
	for _, field := range sorted {
		text, _ := row.At(field).(string)
		copies.Set(field, SortCopy(text))
	}
	return NewObject("_sort", copies)
}
