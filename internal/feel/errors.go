package feel

import "fmt"

// Class is the error class the shared vectors name.
type Class string

const (
	ClassSyntax         Class = "FEEL_SYNTAX"
	ClassUnknownField   Class = "FEEL_UNKNOWN_FIELD"
	ClassType           Class = "FEEL_TYPE"
	ClassArithmeticType Class = "FEEL_ARITHMETIC_TYPE"
	ClassArity          Class = "FEEL_ARITY"
	ClassZeroDivisor    Class = "FEEL_ZERO_DIVISOR"
	ClassDuration       Class = "FEEL_DURATION"
	ClassDate           Class = "FEEL_DATE"
	ClassMappingSyntax  Class = "MAPPING_SYNTAX"
)

// Error is one finding of the parser or the check. Code is the code of 0002: E1 to E4.
type Error struct {
	Class   Class
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

func codeOf(class Class) string {
	switch class {
	case ClassUnknownField:
		return "E2"
	case ClassType, ClassArithmeticType:
		return "E3"
	}
	return "E1"
}

func newError(class Class, format string, args ...any) *Error {
	return &Error{Class: class, Code: codeOf(class), Message: fmt.Sprintf(format, args...)}
}

func syntaxError(format string, args ...any) *Error {
	return newError(ClassSyntax, format, args...)
}

func contextError() *Error {
	return syntaxError("a context literal is no value inside an expression")
}

func arityError(fn string, expected, got int) *Error {
	plural := "s"
	if expected == 1 {
		plural = ""
	}
	return newError(ClassArity, "%s takes %d argument%s, got %d", fn, expected, plural, got)
}

func durationError() *Error {
	return newError(ClassDuration, "duration() takes a literal of the form P<n>D or P<n>W")
}
