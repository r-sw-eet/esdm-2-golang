package pure_test

import (
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

// blueprint-test: V.words
func TestVWords(t *testing.T) {
	pure1(t, "words", []string{"text"}, nil, func(i *pure.Object) any {
		words := pure.Words(vectors.Text(t, i, "text"))
		list := make([]any, len(words))
		for n, word := range words {
			list[n] = word
		}
		return list
	})
}

// blueprint-test: V.sort-copy
func TestVSortCopy(t *testing.T) {
	pure1(t, "sort-copy", []string{"text"}, nil, func(i *pure.Object) any {
		return pure.SortCopy(vectors.Text(t, i, "text"))
	})
}
