package pure_test

import (
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

// blueprint-test: V.parse-params
func TestVParseParams(t *testing.T) {
	suite := vectors.Load(t, "parse-params", []string{"query", "parameters", "raw"}, []string{"error", "errorCode", "query", "parameter"})
	vectors.Check(t, "parse-params", suite.Cases, func(c vectors.Case) any {
		params, refused := pure.ParseParams(vectors.Text(t, c.Input, "query"), c.Input.At("parameters"), vectors.Text(t, c.Input, "raw"))
		if refused == nil {
			return vectors.Value(params)
		}
		_, body := refused.ToHTTP()
		details := body.At("details").(*pure.Object)
		return pure.NewObject("error", body.At("error"), "errorCode", details.At("errorCode"), "query", details.At("query"), "parameter", details.At("parameter"))
	})
}
