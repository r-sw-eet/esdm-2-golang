package emit_test

import (
	"os"
	"strings"
	"testing"
)

// funcText is the text of a top-level function of a Go source, from its signature to its closing brace.
func funcText(t *testing.T, path, name string) string {
	t.Helper()
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, rest, found := strings.Cut(string(text), "\nfunc "+name+"(")
	body, _, closed := strings.Cut(rest, "\n}\n")
	if !found || !closed {
		t.Fatalf("no func %s in %s", name, path)
	}
	return body
}

// The generated apps check signatures with a copy of the generator's own check; the two never drift apart.
func TestRuntimeSignatureCheckIsThePureOne(t *testing.T) {
	runtime := funcText(t, "../../runtime/external/esdm/external.go.txt", "SignatureOK")
	if pure := funcText(t, "../pure/signature.go", "SignatureOK"); runtime != pure {
		t.Errorf("SignatureOK of the runtime is not the one of internal/pure:\n%s\n---\n%s", runtime, pure)
	}
}
