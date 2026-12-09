package pure

import (
	"math"
	"strings"
	"unicode/utf8"
)

var suffixes = []string{"ern", "em", "en", "er", "es", "e", "s", "n"}

// Stem is the light German stemmer: it cuts the longest suffix that keeps `ue`, `ae` and `oe` whole, only when at
// least 5 characters remain; a shorter suffix is never tried for length.
func Stem(word string) string {
	for _, suffix := range suffixes {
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
