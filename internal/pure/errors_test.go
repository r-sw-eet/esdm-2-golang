package pure_test

import (
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

func refusal(t *testing.T, i *pure.Object) *pure.APIError {
	text := func(name string) string {
		value, _ := i.At(name).(string)
		return value
	}
	command := text("command")
	switch code := i.At("errorCode"); code {
	case "ILLEGAL_TRANSITION":
		if state, ok := i.At("state").(string); ok {
			return pure.IllegalTransition(command, &state)
		}
		return pure.IllegalTransition(command, nil)
	case "GUARD_VIOLATION":
		return pure.GuardViolation(command, text("guard"))
	case "INVARIANT_VIOLATION":
		return pure.InvariantViolation(command, text("boundary"), text("invariant"))
	case "SUBJECT_NOT_PRISTINE":
		return pure.SubjectNotPristine(text("subject"))
	case "CONCURRENCY_CONFLICT":
		return pure.ConcurrencyConflict(command)
	case "CONCURRENT_WRITE":
		return pure.ConcurrentWrite(command, text("boundary"), pure.BoundaryAttempts)
	case "INVALID_ID":
		if i.At("limit") != nil {
			return pure.LongID()
		}
		return pure.InvalidID()
	case "BODY_TOO_LARGE":
		if i.At("limit") != nil {
			return pure.BodyTooLarge()
		}
		return pure.EventTooLarge("bad request")
	case "NOT_FOUND":
		return pure.NotFound("There is nothing at this path", "errorCode", "NOT_FOUND")
	case "UNAUTHORIZED":
		return pure.Unauthorized()
	case nil:
		failure := pure.Internal(text("message"))
		if cause := text("cause"); cause != "" {
			failure = failure.CausedBy(errors.New(cause))
		}
		return failure
	default:
		t.Fatalf("no builder for %v", code)
		return nil
	}
}

// blueprint-test: V.error-envelope
func TestVErrorEnvelope(t *testing.T) {
	input := []string{"errorCode", "command", "state", "guard", "boundary", "invariant", "subject", "message", "cause", "limit"}
	suite := vectors.Load(t, "error-envelope", input, nil)
	vectors.Check(t, "error-envelope", suite.Cases, func(c vectors.Case) any {
		status, body := refusal(t, c.Input).ToHTTP()
		return vectors.Value(pure.NewObject("status", pure.Number(status), "body", body))
	})
	vectors.Check(t, "error-envelope", suite.Cases, func(c vectors.Case) any {
		recorder := httptest.NewRecorder()
		refusal(t, c.Input).WriteHTTP(recorder)
		body, err := pure.ParseJSON(recorder.Body.Bytes())
		if err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
		return vectors.Value(pure.NewObject("status", pure.Number(recorder.Code), "body", body))
	})
}
