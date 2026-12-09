package pure_test

import (
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

// blueprint-test: V.stem
func TestVStem(t *testing.T) {
	pure1(t, "stem", []string{"word"}, nil, func(i *pure.Object) any {
		return pure.Stem(vectors.Text(t, i, "word"))
	})
}

// blueprint-test: V.osa-distance
func TestVOSADistance(t *testing.T) {
	pure1(t, "osa-distance", []string{"a", "b", "max"}, nil, func(i *pure.Object) any {
		limit := int(vectors.Int(t, i, "max"))
		distance := pure.OSADistance(vectors.Text(t, i, "a"), vectors.Text(t, i, "b"), limit)
		if distance > limit {
			return nil
		}
		return pure.Number(distance)
	})
}

// blueprint-test: V.distance-m
func TestVDistanceM(t *testing.T) {
	pure1(t, "distance-m", []string{"lat1", "lng1", "lat2", "lng2"}, []string{"tolerance"}, func(i *pure.Object) any {
		f := func(name string) float64 { return vectors.Float(t, i, name) }
		return pure.Number(pure.DistanceM(f("lat1"), f("lng1"), f("lat2"), f("lng2")))
	})
}
