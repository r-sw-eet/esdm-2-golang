package pure_test

import (
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

// blueprint-test: V.check-payload
func TestVCheckPayload(t *testing.T) {
	suite := vectors.Load(t, "check-payload", []string{"payload"}, []string{"error", "path"})
	schema := suite.Data.At("schema")
	vectors.Check(t, "check-payload", suite.Cases, func(c vectors.Case) any {
		issues := pure.Shape(c.Input.At("payload"), schema)
		if len(issues) == 0 {
			return vectors.Value("accepted")
		}
		return pure.NewObject("error", "SCHEMA_MISMATCH", "path", issues[0].Path)
	})
}

func command(field any) *pure.Object {
	return pure.NewObject("type", "object", "properties", pure.NewObject("field", field))
}

// blueprint-test: V.open-value
func TestVOpenValue(t *testing.T) {
	suite := vectors.Load(t, "open-value", []string{"value"}, []string{"error"})
	for _, schema := range []struct {
		name   string
		field  *pure.Object
		object bool
	}{{"an object", pure.NewObject("type", "object"), true}, {"no type", pure.NewObject(), false}} {
		var wanted []vectors.Case
		for _, c := range suite.Cases {
			if _, isObject := c.Input.At("value").(*pure.Object); isObject || !schema.object {
				wanted = append(wanted, c)
			}
		}
		vectors.Check(t, "open-value of "+schema.name, wanted, func(c vectors.Case) any {
			var data any = pure.NewObject("field", pure.Clone(c.Input.At("value")))
			found := pure.JudgeCommand(&data, command(schema.field), "")
			switch {
			case len(found) == 0 && pure.Same(data.(*pure.Object).At("field"), c.Input.At("value")):
				return vectors.Value("kept")
			case len(found) == 0:
				return vectors.Value("changed")
			case len(found) == 1 && pure.Same(found[0].Path, []any{"data", "field"}):
				return pure.NewObject("error", "INVALID_INPUT")
			}
			return pure.NewObject("error", pure.Told(found))
		})
	}
}

// blueprint-test: V.door-value
func TestVDoorValue(t *testing.T) {
	suite := vectors.Load(t, "door-value", []string{"schema", "value"}, []string{"error", "path"})
	vectors.Check(t, "door-value", suite.Cases, func(c vectors.Case) any {
		var data any = pure.NewObject("field", pure.Clone(c.Input.At("value")))
		found := pure.JudgeCommand(&data, command(c.Input.At("schema")), "")
		if len(found) == 0 {
			return vectors.Value(data.(*pure.Object).At("field"))
		}
		return pure.NewObject("error", "INVALID_INPUT", "path", found[0].Path[2:])
	})
}
