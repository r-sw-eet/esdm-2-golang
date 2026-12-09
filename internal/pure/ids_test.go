package pure_test

import (
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

func pure1(t *testing.T, name string, input, expect []string, answer func(*pure.Object) any) {
	t.Helper()
	suite := vectors.Load(t, name, input, expect)
	vectors.Check(t, name, suite.Cases, func(c vectors.Case) any { return vectors.Value(answer(c.Input)) })
}

// blueprint-test: V.safe-id
func TestVSafeID(t *testing.T) {
	suite := vectors.Load(t, "safe-id", []string{"id"}, []string{"error"})
	vectors.Check(t, "safe-id", suite.Cases, func(c vectors.Case) any {
		if _, err := pure.AssertSafeID(c.Input.At("id")); err != nil {
			return pure.NewObject("error", err.Code())
		}
		return vectors.Value(true)
	})
}

// blueprint-test: V.minted-id-v5
func TestVMintedIDV5(t *testing.T) {
	pure1(t, "minted-id-v5", []string{"causation"}, nil, func(i *pure.Object) any {
		causation := vectors.Text(t, i, "causation")
		return pure.MintedID(&causation)
	})
}

// blueprint-test: V.causation-id
func TestVCausationID(t *testing.T) {
	pure1(t, "causation-id", []string{"reactor", "eventId", "index"}, nil, func(i *pure.Object) any {
		return pure.CausationID(vectors.Text(t, i, "reactor"), vectors.Text(t, i, "eventId"), int(vectors.Int(t, i, "index")))
	})
}

// blueprint-test: V.outbox-id
func TestVOutboxID(t *testing.T) {
	pure1(t, "outbox-id", []string{"manager", "instance", "trigger", "index"}, nil, func(i *pure.Object) any {
		return pure.OutboxID(vectors.Text(t, i, "manager"), vectors.Text(t, i, "instance"), vectors.Text(t, i, "trigger"), int(vectors.Int(t, i, "index")))
	})
}

// blueprint-test: V.arming-id
func TestVArmingID(t *testing.T) {
	pure1(t, "arming-id", []string{"manager", "instance", "timer", "trigger"}, nil, func(i *pure.Object) any {
		return pure.ArmingID(vectors.Text(t, i, "manager"), vectors.Text(t, i, "instance"), vectors.Text(t, i, "timer"), vectors.Text(t, i, "trigger"))
	})
}
