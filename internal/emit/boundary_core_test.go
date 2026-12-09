package emit_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The boundary core of the apps is internal/boundary as it is, on the esdm package of the app instead of pure.
func TestBoundaryCoreOfTheAppsIsTheProvenOne(t *testing.T) {
	proven, err := os.ReadFile(filepath.Join("..", "boundary", "boundary.go"))
	if err != nil {
		t.Fatal(err)
	}
	copied, err := os.ReadFile(filepath.Join("..", "..", "runtime", "boundary", "common", "dcb", "boundary.go.txt"))
	if err != nil {
		t.Fatal(err)
	}
	want := strings.ReplaceAll(string(proven), `"github.com/r-sw-eet/esdm-2-golang/internal/pure"`, `"__MODULE__/esdm"`)
	want = strings.NewReplacer("// Package boundary is", "// Package dcb is", "\npackage boundary\n", "\npackage dcb\n").Replace(want)
	want = regexp.MustCompile(`\bpure\.`).ReplaceAllString(want, "esdm.")
	if want != string(copied) {
		t.Error("runtime/boundary/common/dcb/boundary.go.txt is no longer internal/boundary/boundary.go on the app's esdm")
	}
}
