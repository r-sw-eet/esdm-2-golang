package pure_test

import (
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

// blueprint-test: V.signature
func TestVSignature(t *testing.T) {
	pure1(t, "signature", []string{"kind", "secret", "body", "header"}, nil, func(i *pure.Object) any {
		t.Setenv("VECTOR_SECRET", vectors.Text(t, i, "secret"))
		var header *string
		if sent, ok := i.At("header").(string); ok {
			header = &sent
		}
		return pure.SignatureOK(vectors.Text(t, i, "kind"), "VECTOR_SECRET", header, []byte(vectors.Text(t, i, "body")))
	})
}
